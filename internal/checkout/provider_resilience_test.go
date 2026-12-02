package checkout

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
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
