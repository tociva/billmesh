package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestProviderPartialAndTotalOutageRecoveryPreservesPinnedSessions(t *testing.T) {
	primary := newFakeProviderAdapter("primary", "test")
	secondary := newFakeProviderAdapter("secondary", "test")
	registry, err := NewRegistry(primary, secondary)
	if err != nil {
		t.Fatal(err)
	}
	pinned := primary.Identity()

	primary.health = AdapterReadiness{Code: ProviderFailureRateLimited}
	report := registry.Readiness(context.Background())
	if !report.Ready {
		t.Fatal("a partial provider outage made the entire payment capability unavailable")
	}
	resolved, err := registry.ResolvePinned(pinned)
	if err != nil || resolved.Identity() != pinned {
		t.Fatalf("partial outage changed persisted provider pin: identity=%+v err=%v", resolved.Identity(), err)
	}

	secondary.health = AdapterReadiness{Code: ProviderFailureUnavailable}
	if registry.Readiness(context.Background()).Ready {
		t.Fatal("total provider outage was reported ready")
	}

	primary.health = AdapterReadiness{Healthy: true}
	if !registry.Readiness(context.Background()).Ready {
		t.Fatal("provider capability did not recover after health restoration")
	}
	object, err := resolved.CreateOrRecover(context.Background(), validProviderObjectRequest())
	if err != nil || object.ObjectReference == "" {
		t.Fatalf("pinned provider was unusable after recovery: object=%+v err=%v", object, err)
	}
}

func TestProviderPolicyFailoverRoutesOnlyNewSessionsAndPreservesConsumerContract(t *testing.T) {
	primary := newFakeProviderAdapter("primary", "production")
	secondary := newFakeProviderAdapter("secondary", "production")
	registry, err := NewRegistry(primary, secondary)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewSelectionPolicyWithFailovers(
		primary.Identity().Key(), nil,
		[]ProviderKey{primary.Identity().Key(), secondary.Identity().Key()},
	)
	if err != nil {
		t.Fatal(err)
	}
	selectionContext := SelectionContext{
		Application: "daybook", Environment: "production", MerchantAccount: "merchant-test",
		ProductID: uuid.New(), Currency: "INR", RolloutCohortKey: "account-1",
	}

	beforeOutage, err := policy.Select(context.Background(), registry, selectionContext)
	if err != nil || beforeOutage.Identity != primary.Identity() || beforeOutage.Rule != "default" {
		t.Fatalf("initial selection=%+v error=%v", beforeOutage, err)
	}
	primary.health = AdapterReadiness{Code: ProviderFailureUnavailable}
	duringOutage, err := policy.Select(context.Background(), registry, selectionContext)
	if err != nil || duringOutage.Identity != secondary.Identity() ||
		!strings.Contains(duringOutage.Rule, "failover:secondary/production") {
		t.Fatalf("failover selection=%+v error=%v", duringOutage, err)
	}
	pinned, err := policy.ResolveExisting(registry, beforeOutage.Identity)
	if err != nil || pinned.Identity() != primary.Identity() {
		t.Fatalf("in-flight provider pin=%+v error=%v", pinned, err)
	}

	primary.health = AdapterReadiness{Healthy: true}
	afterRecovery, err := policy.Select(context.Background(), registry, selectionContext)
	if err != nil || afterRecovery.Identity != primary.Identity() || afterRecovery.Rule != "default" {
		t.Fatalf("recovered selection=%+v error=%v", afterRecovery, err)
	}

	public := NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque-token", time.Date(2026, 12, 3, 12, 15, 0, 0, time.UTC),
		"https://app.example/billing/return", "https://app.example/billing/cancel",
	)
	var reference []byte
	for _, purpose := range []Purpose{PurposeSubscriptionTransition, PurposeCreditPackPurchase} {
		for _, selection := range []ProviderSelection{beforeOutage, duringOutage} {
			encoded, err := json.Marshal(struct {
				Purpose  Purpose        `json:"purpose"`
				Checkout HostedCheckout `json:"checkout"`
			}{Purpose: purpose, Checkout: public})
			if err != nil {
				t.Fatal(err)
			}
			contractOnly, err := json.Marshal(struct {
				Checkout HostedCheckout `json:"checkout"`
			}{Checkout: public})
			if err != nil {
				t.Fatal(err)
			}
			if reference == nil {
				reference = contractOnly
			} else if string(contractOnly) != string(reference) {
				t.Fatalf("provider failover changed consumer checkout: %s != %s", contractOnly, reference)
			}
			for _, forbidden := range []string{"primary", "secondary", "provider", selection.Identity.Provider} {
				if strings.Contains(string(encoded), forbidden) {
					t.Fatalf("%s consumer contract exposed %q after failover: %s", purpose, forbidden, encoded)
				}
			}
		}
	}
}

func TestProviderPolicyFailoverFailsClosedWhenEveryConfiguredAdapterIsUnavailable(t *testing.T) {
	primary := newFakeProviderAdapter("primary", "test")
	secondary := newFakeProviderAdapter("secondary", "test")
	primary.health = AdapterReadiness{Code: ProviderFailureUnavailable}
	secondary.health = AdapterReadiness{Code: ProviderFailureRateLimited}
	registry, err := NewRegistry(primary, secondary)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewSelectionPolicyWithFailovers(primary.Identity().Key(), nil, []ProviderKey{secondary.Identity().Key()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = policy.Select(context.Background(), registry, SelectionContext{
		Application: "daybook", Environment: "test", MerchantAccount: "merchant-test",
		ProductID: uuid.New(), Currency: "INR", RolloutCohortKey: "account-1",
	})
	var adapterError *AdapterError
	if !errors.As(err, &adapterError) || adapterError.Code() != ProviderFailureUnavailable {
		t.Fatalf("total-outage selection error=%v", err)
	}
}

func TestProviderLatencyCancellationReleasesAllCallResources(t *testing.T) {
	const calls = 16
	adapter := &blockingProviderAdapter{
		fakeProviderAdapter: newFakeProviderAdapter("slow", "test"),
		entered:             make(chan struct{}, calls),
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wait sync.WaitGroup
	errorsSeen := make(chan error, calls)
	for range calls {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := adapter.CreateOrRecover(ctx, validProviderObjectRequest())
			errorsSeen <- err
		}()
	}
	for range calls {
		<-adapter.entered
	}
	cancel()
	wait.Wait()
	close(errorsSeen)
	for err := range errorsSeen {
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("slow provider call returned %v, want cancellation", err)
		}
	}
	if adapter.active.Load() != 0 || adapter.maximum.Load() > calls {
		t.Fatalf("provider call resources did not drain: active=%d maximum=%d", adapter.active.Load(), adapter.maximum.Load())
	}
}

type blockingProviderAdapter struct {
	*fakeProviderAdapter
	entered chan struct{}
	active  atomic.Int64
	maximum atomic.Int64
}

func (a *blockingProviderAdapter) CreateOrRecover(ctx context.Context, _ ProviderObjectRequest) (ProviderObject, error) {
	active := a.active.Add(1)
	defer a.active.Add(-1)
	for {
		maximum := a.maximum.Load()
		if active <= maximum || a.maximum.CompareAndSwap(maximum, active) {
			break
		}
	}
	a.entered <- struct{}{}
	<-ctx.Done()
	return ProviderObject{}, ctx.Err()
}
