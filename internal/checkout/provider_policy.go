package checkout

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
)

const rolloutBuckets = 10_000

// SelectionContext contains trusted Billmesh routing inputs. RequestedProvider
// and RequestedEnvironment are untrusted guard fields: any non-empty value is
// rejected rather than treated as a routing hint.
type SelectionContext struct {
	Application          string
	Environment          string
	MerchantAccount      string
	ProductID            uuid.UUID
	Currency             string
	Features             []string
	RolloutCohortKey     string
	RequestedProvider    string
	RequestedEnvironment string
}

func (c SelectionContext) Validate() error {
	if c.RequestedProvider != "" || c.RequestedEnvironment != "" {
		return ErrProviderSelectionControlled
	}
	if strings.TrimSpace(c.Application) == "" || strings.TrimSpace(c.Environment) == "" {
		return errors.New("provider selection requires application and environment")
	}
	if strings.TrimSpace(c.MerchantAccount) == "" || c.ProductID == uuid.Nil {
		return errors.New("provider selection requires merchant account and product")
	}
	if err := (Money{AmountMinor: 1, Currency: c.Currency}).Validate(); err != nil {
		return err
	}
	return nil
}

type SelectionRule struct {
	Name            string
	Priority        int
	Application     string
	Environment     string
	MerchantAccount string
	ProductID       uuid.UUID
	Currency        string
	Feature         string
	CohortStart     uint16
	CohortEnd       uint16
	Target          ProviderKey
}

func (r SelectionRule) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("provider selection rule requires a name")
	}
	if err := r.Target.Validate(); err != nil {
		return fmt.Errorf("provider selection rule target: %w", err)
	}
	if r.Currency != "" {
		if err := (Money{AmountMinor: 1, Currency: r.Currency}).Validate(); err != nil {
			return fmt.Errorf("provider selection rule currency: %w", err)
		}
	}
	if r.CohortEnd > rolloutBuckets || r.CohortStart > r.CohortEnd {
		return errors.New("provider rollout cohort range must be within 0..10000")
	}
	if r.CohortStart != 0 && r.CohortStart == r.CohortEnd {
		return errors.New("provider rollout cohort range cannot be empty")
	}
	return nil
}

func (r SelectionRule) matches(context SelectionContext) bool {
	if r.Application != "" && r.Application != context.Application {
		return false
	}
	if r.Environment != "" && r.Environment != context.Environment {
		return false
	}
	if r.MerchantAccount != "" && r.MerchantAccount != context.MerchantAccount {
		return false
	}
	if r.ProductID != uuid.Nil && r.ProductID != context.ProductID {
		return false
	}
	if r.Currency != "" && r.Currency != context.Currency {
		return false
	}
	if r.Feature != "" && !containsString(context.Features, r.Feature) {
		return false
	}
	if r.CohortEnd > r.CohortStart {
		if context.RolloutCohortKey == "" {
			return false
		}
		bucket := rolloutBucket(context.RolloutCohortKey)
		if bucket < r.CohortStart || bucket >= r.CohortEnd {
			return false
		}
	}
	return true
}

type SelectionPolicy struct {
	defaultTarget ProviderKey
	rules         []SelectionRule
	fallbacks     []ProviderKey
}

func NewSelectionPolicy(defaultTarget ProviderKey, rules []SelectionRule) (*SelectionPolicy, error) {
	return NewSelectionPolicyWithFailovers(defaultTarget, rules, nil)
}

// NewSelectionPolicyWithFailovers configures an explicit ordered fallback
// chain for new sessions. Existing sessions never evaluate this chain: they
// resolve only their exact persisted adapter identity through ResolveExisting.
func NewSelectionPolicyWithFailovers(defaultTarget ProviderKey, rules []SelectionRule, fallbacks []ProviderKey) (*SelectionPolicy, error) {
	if err := defaultTarget.Validate(); err != nil {
		return nil, fmt.Errorf("default provider target: %w", err)
	}
	ordered := append([]SelectionRule(nil), rules...)
	for _, rule := range ordered {
		if err := rule.Validate(); err != nil {
			return nil, fmt.Errorf("invalid provider selection rule: %w", err)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Priority > ordered[j].Priority })
	orderedFallbacks := append([]ProviderKey(nil), fallbacks...)
	seen := make(map[ProviderKey]struct{}, len(orderedFallbacks))
	for _, fallback := range orderedFallbacks {
		if err := fallback.Validate(); err != nil {
			return nil, fmt.Errorf("invalid provider failover target: %w", err)
		}
		if _, exists := seen[fallback]; exists {
			return nil, fmt.Errorf("duplicate provider failover target %s", fallback)
		}
		seen[fallback] = struct{}{}
	}
	return &SelectionPolicy{defaultTarget: defaultTarget, rules: ordered, fallbacks: orderedFallbacks}, nil
}

type ProviderSelection struct {
	Identity AdapterIdentity
	Rule     string
}

func (p *SelectionPolicy) Select(ctx context.Context, registry *Registry, input SelectionContext) (ProviderSelection, error) {
	if p == nil || registry == nil {
		return ProviderSelection{}, errors.New("provider selection requires policy and registry")
	}
	if err := input.Validate(); err != nil {
		return ProviderSelection{}, err
	}
	target := p.defaultTarget
	ruleName := "default"
	for _, rule := range p.rules {
		if rule.matches(input) {
			target = rule.Target
			ruleName = rule.Name
			break
		}
	}
	candidates := make([]ProviderKey, 0, 1+len(p.fallbacks))
	candidates = append(candidates, target)
	for _, fallback := range p.fallbacks {
		if fallback != target {
			candidates = append(candidates, fallback)
		}
	}
	var primaryError error
	for index, candidate := range candidates {
		adapter, err := selectProviderCandidate(ctx, registry, candidate, input)
		if err != nil {
			if index == 0 {
				primaryError = err
			}
			continue
		}
		selectedRule := ruleName
		if index > 0 {
			selectedRule += "/failover:" + candidate.String()
		}
		return ProviderSelection{Identity: adapter.Identity(), Rule: selectedRule}, nil
	}
	return ProviderSelection{}, primaryError
}

func selectProviderCandidate(ctx context.Context, registry *Registry, target ProviderKey, input SelectionContext) (ProviderAdapter, error) {
	adapter, err := registry.Resolve(target)
	if err != nil {
		return nil, err
	}
	capabilities := adapter.Capabilities()
	if !capabilities.Enabled {
		return nil, NewAdapterError("select", ProviderFailureDisabled, false, nil)
	}
	if !capabilities.SupportsCurrency(input.Currency) {
		return nil, NewAdapterError("select", ProviderFailureUnsupportedCurrency, false, nil)
	}
	if !capabilities.SupportsFeatures(input.Features) {
		return nil, NewAdapterError("select", ProviderFailureUnavailable, false, nil)
	}
	health := adapter.Readiness(ctx)
	if err := health.Validate(); err != nil {
		return nil, NewAdapterError("readiness", ProviderFailureMalformedResponse, true, err)
	}
	if !health.Healthy {
		return nil, NewAdapterError("select", health.Code, true, nil)
	}
	return adapter, nil
}

// ResolveExisting intentionally does not evaluate current rules. The persisted
// identity is the only routing input for an in-flight session.
func (p *SelectionPolicy) ResolveExisting(registry *Registry, identity AdapterIdentity) (ProviderAdapter, error) {
	if p == nil || registry == nil {
		return nil, errors.New("existing provider resolution requires policy and registry")
	}
	return registry.ResolvePinned(identity)
}

func rolloutBucket(key string) uint16 {
	digest := sha256.Sum256([]byte(key))
	return uint16(binary.BigEndian.Uint64(digest[:8]) % rolloutBuckets)
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
