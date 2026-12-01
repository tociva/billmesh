package checkout

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// HostedLaunchSession is loaded from the authenticated checkout session. It is
// internal server state and is never serialized into the consumer contract.
type HostedLaunchSession struct {
	SessionID       uuid.UUID
	State           string
	ExpiresAt       time.Time
	Identity        AdapterIdentity
	ObjectReference string
}

func (s HostedLaunchSession) Validate(now time.Time) error {
	if s.SessionID == uuid.Nil || strings.TrimSpace(s.ObjectReference) == "" {
		return errors.New("hosted launch requires session and provider object references")
	}
	if err := s.Identity.Validate(); err != nil {
		return err
	}
	if s.ExpiresAt.IsZero() || !now.UTC().Before(s.ExpiresAt.UTC()) {
		return errors.New("hosted checkout session is expired")
	}
	if s.State != "open" && s.State != "abandoned" {
		return errors.New("hosted checkout session is not launchable")
	}
	return nil
}

// PrepareHostedLaunch is the only generic orchestration path that exposes
// adapter launch data. Applications receive HostedCheckout instead and cannot
// call this function without an authenticated Billmesh checkout session.
func PrepareHostedLaunch(ctx context.Context, registry *Registry, session HostedLaunchSession, now time.Time) (HostedLaunchData, error) {
	if registry == nil {
		return HostedLaunchData{}, errors.New("hosted launch requires a provider registry")
	}
	if err := session.Validate(now); err != nil {
		return HostedLaunchData{}, err
	}
	adapter, err := registry.ResolvePinned(session.Identity)
	if err != nil {
		return HostedLaunchData{}, err
	}
	readiness := adapter.Readiness(ctx)
	if !readiness.Healthy {
		return HostedLaunchData{}, NewAdapterError("launch", readiness.Code, true, nil)
	}
	return adapter.PrepareLaunch(ctx, LaunchRequest{
		SessionID: session.SessionID, ObjectReference: session.ObjectReference,
	})
}
