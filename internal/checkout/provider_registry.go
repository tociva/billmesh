package checkout

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/google/uuid"
)

var (
	ErrAdapterNotRegistered        = errors.New("payment provider adapter is not registered")
	ErrProviderSelectionControlled = errors.New("payment provider selection is controlled by Billmesh")
)

type Registry struct {
	mu       sync.RWMutex
	adapters map[ProviderKey]ProviderAdapter
}

func NewRegistry(adapters ...ProviderAdapter) (*Registry, error) {
	registry := &Registry{adapters: make(map[ProviderKey]ProviderAdapter, len(adapters))}
	for _, adapter := range adapters {
		if err := registry.Register(adapter); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

func (r *Registry) Register(adapter ProviderAdapter) error {
	if adapter == nil {
		return errors.New("cannot register a nil payment provider adapter")
	}
	identity := adapter.Identity()
	if err := identity.Validate(); err != nil {
		return fmt.Errorf("invalid adapter identity: %w", err)
	}
	if err := adapter.Capabilities().Validate(); err != nil {
		return fmt.Errorf("invalid adapter capabilities: %w", err)
	}
	key := identity.Key()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.adapters == nil {
		r.adapters = make(map[ProviderKey]ProviderAdapter)
	}
	if _, exists := r.adapters[key]; exists {
		return fmt.Errorf("payment provider adapter %s is already registered", key)
	}
	r.adapters[key] = adapter
	return nil
}

func (r *Registry) Resolve(key ProviderKey) (ProviderAdapter, error) {
	if err := key.Validate(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	adapter := r.adapters[key]
	r.mu.RUnlock()
	if adapter == nil {
		return nil, fmt.Errorf("%w: %s", ErrAdapterNotRegistered, key)
	}
	return adapter, nil
}

// ResolvePinned bypasses current selection policy and requires the exact
// persisted merchant identity and adapter contract version.
func (r *Registry) ResolvePinned(identity AdapterIdentity) (ProviderAdapter, error) {
	if err := identity.Validate(); err != nil {
		return nil, err
	}
	adapter, err := r.Resolve(identity.Key())
	if err != nil {
		return nil, err
	}
	if adapter.Identity() != identity {
		return nil, errors.New("registered adapter does not match the persisted provider pin")
	}
	return adapter, nil
}

type AdapterDiagnostic struct {
	Provider            string          `json:"provider"`
	Environment         string          `json:"environment"`
	ContractVersion     uint16          `json:"contract_version"`
	Enabled             bool            `json:"enabled"`
	Healthy             bool            `json:"healthy"`
	FailureCode         ProviderFailure `json:"failure_code,omitempty"`
	SupportedCurrencies []string        `json:"supported_currencies"`
	Features            []string        `json:"features"`
}

type PaymentReadiness struct {
	Capability string              `json:"capability"`
	Ready      bool                `json:"ready"`
	Adapters   []AdapterDiagnostic `json:"adapters"`
}

// Readiness returns only generic capability state and safe diagnostics. It has
// no credential, endpoint, merchant-account, launch-payload, or raw-error field.
func (r *Registry) Readiness(ctx context.Context) PaymentReadiness {
	r.mu.RLock()
	adapters := make([]ProviderAdapter, 0, len(r.adapters))
	for _, adapter := range r.adapters {
		adapters = append(adapters, adapter)
	}
	r.mu.RUnlock()
	sort.Slice(adapters, func(i, j int) bool {
		return adapters[i].Identity().Key().String() < adapters[j].Identity().Key().String()
	})

	report := PaymentReadiness{Capability: "payments", Adapters: make([]AdapterDiagnostic, 0, len(adapters))}
	for _, adapter := range adapters {
		identity := adapter.Identity()
		capabilities := adapter.Capabilities()
		health := adapter.Readiness(ctx)
		if err := health.Validate(); err != nil {
			health = AdapterReadiness{Code: ProviderFailureMalformedResponse}
		}
		ready := capabilities.Enabled && health.Healthy
		report.Ready = report.Ready || ready
		report.Adapters = append(report.Adapters, AdapterDiagnostic{
			Provider:            identity.Provider,
			Environment:         identity.Environment,
			ContractVersion:     identity.ContractVersion,
			Enabled:             capabilities.Enabled,
			Healthy:             health.Healthy,
			FailureCode:         health.Code,
			SupportedCurrencies: sortedStrings(capabilities.SupportedCurrencies),
			Features:            sortedStrings(capabilities.Features),
		})
	}
	return report
}

// ProviderPinPersister must commit the immutable session identity before a
// provider-side mutation is attempted.
type ProviderPinPersister interface {
	PersistProviderPin(context.Context, uuid.UUID, int64, AdapterIdentity) error
}

type MutationCoordinator struct {
	registry  *Registry
	persister ProviderPinPersister
}

func NewMutationCoordinator(registry *Registry, persister ProviderPinPersister) (*MutationCoordinator, error) {
	if registry == nil || persister == nil {
		return nil, errors.New("provider mutation coordinator requires registry and pin persister")
	}
	return &MutationCoordinator{registry: registry, persister: persister}, nil
}

func (c *MutationCoordinator) CreateOrRecover(
	ctx context.Context,
	selection ProviderSelection,
	expectedSessionVersion int64,
	request ProviderObjectRequest,
) (ProviderObject, error) {
	if err := request.Validate(); err != nil {
		return ProviderObject{}, err
	}
	if expectedSessionVersion < 1 {
		return ProviderObject{}, errors.New("provider mutation requires a positive session version")
	}
	adapter, err := c.registry.ResolvePinned(selection.Identity)
	if err != nil {
		return ProviderObject{}, err
	}
	if err := c.persister.PersistProviderPin(ctx, request.SessionID, expectedSessionVersion, selection.Identity); err != nil {
		return ProviderObject{}, fmt.Errorf("persist provider pin: %w", err)
	}
	return adapter.CreateOrRecover(ctx, request)
}
