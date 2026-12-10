package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

type delegationFixture struct {
	key           *ecdsa.PrivateKey
	kid           string
	issuer        string
	audience      string
	server        *httptest.Server
	registry      DelegationClientRegistry
	jwksMu        sync.RWMutex
	jwksWait      <-chan struct{}
	jwksHits      atomic.Int32
	failDiscovery atomic.Bool
}

func newDelegationFixture(t *testing.T) *delegationFixture {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	fixture := &delegationFixture{key: key, kid: "delegation-test-key", audience: "https://api.billmesh.test"}
	mux := http.NewServeMux()
	fixture.server = httptest.NewServer(mux)
	fixture.issuer = fixture.server.URL + "/delegation"
	mux.HandleFunc("GET /discovery", func(w http.ResponseWriter, _ *http.Request) {
		if fixture.failDiscovery.Swap(false) {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": fixture.issuer, "jwks_uri": fixture.server.URL + "/jwks",
			"delegated_access_signing_alg_values_supported": []string{"ES256"},
			"authorization_details_types_supported":         []string{delegationAuthorizationDetailsType},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		fixture.jwksHits.Add(1)
		fixture.jwksMu.RLock()
		wait := fixture.jwksWait
		fixture.jwksMu.RUnlock()
		if wait != nil {
			<-wait
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{
			"kty": "EC", "crv": "P-256", "use": "sig", "alg": "ES256", "kid": fixture.kid,
			"x": base64.RawURLEncoding.EncodeToString(fixture.key.X.FillBytes(make([]byte, 32))),
			"y": base64.RawURLEncoding.EncodeToString(fixture.key.Y.FillBytes(make([]byte, 32))),
		}}})
	})
	fixture.registry, err = NewDelegationClientRegistry([]DelegationClientRegistration{{
		AuthorizerClientID: "daybook-authorizer", ActorClientID: "daybook-billing-user",
		Scope: "billmesh.billing", Type: ClientBilling, ActorType: "user", App: "daybook", Environment: "test", ContextProfileVersion: 1,
	}})
	require.NoError(t, err)
	return fixture
}

func (f *delegationFixture) close() { f.server.Close() }

func (f *delegationFixture) blockJWKS(wait <-chan struct{}) {
	f.jwksMu.Lock()
	f.jwksWait = wait
	f.jwksMu.Unlock()
}

func (f *delegationFixture) token(t *testing.T, mutate func(jwt.MapClaims)) string {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	claims := jwt.MapClaims{
		"iss": f.issuer, "aud": f.audience, "sub": "user-123", "iat": now.Unix(), "nbf": now.Unix(),
		"exp": now.Add(5 * time.Minute).Unix(), "jti": "token-123", "client_id": "daybook-billing-user",
		"act": map[string]any{"sub": "daybook-billing-user"}, "scope": "billmesh.billing",
		"authorization_details": []any{map[string]any{
			"type": delegationAuthorizationDetailsType, "grant_id": "grant-123",
			"authorizer_client_id": "daybook-authorizer", "context_profile_version": 1,
			"context": map[string]any{"type": billmeshContextType, "org_id": "org-123"},
		}},
	}
	if mutate != nil {
		mutate(claims)
	}
	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["kid"] = f.kid
	token.Header["typ"] = "at+jwt"
	raw, err := token.SignedString(f.key)
	require.NoError(t, err)
	return raw
}

func (f *delegationFixture) verifier() *DelegationVerifier {
	return NewDelegationVerifier(f.issuer, f.audience, f.server.URL+"/discovery", f.registry, f.server.Client())
}

func TestDelegationVerifierMapsTrustedPairAndContext(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	claims, err := fixture.verifier().Verify(context.Background(), fixture.token(t, nil))
	require.NoError(t, err)
	require.Equal(t, "daybook-authorizer", claims.AuthorizerClientID)
	require.Equal(t, "org-123", claims.OrgID)
	require.Equal(t, "user", claims.ActorType)
	require.Equal(t, ClientBilling, claims.ClientType)
}

func TestDelegationVerifierWarmPopulatesCacheBeforeVerification(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	verifier := fixture.verifier()

	var observations []DelegationVerifierObservation
	verifier.SetObserver(func(observation DelegationVerifierObservation) {
		observations = append(observations, observation)
	})
	require.NoError(t, verifier.Warm(context.Background()))
	require.Equal(t, int32(1), fixture.jwksHits.Load())

	_, err := verifier.Verify(context.Background(), fixture.token(t, nil))
	require.NoError(t, err)
	require.Equal(t, int32(1), fixture.jwksHits.Load())
	require.Len(t, observations, 2)
	require.Equal(t, "startup", observations[0].Mode)
	require.Equal(t, "success", observations[0].Outcome)
	require.Equal(t, "cache", observations[1].KeySource)
}

func TestDelegationVerifierWarmCallsShareRefreshSlot(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	verifier := fixture.verifier()
	blocked := make(chan struct{})
	fixture.blockJWKS(blocked)

	warmDone := make(chan error, 1)
	go func() {
		warmDone <- verifier.Warm(context.Background())
	}()
	require.Eventually(t, func() bool { return fixture.jwksHits.Load() == 1 }, time.Second, time.Millisecond)

	secondWarmDone := make(chan error, 1)
	go func() {
		secondWarmDone <- verifier.Warm(context.Background())
	}()
	require.Never(t, func() bool { return fixture.jwksHits.Load() > 1 }, 100*time.Millisecond, time.Millisecond)

	close(blocked)
	require.NoError(t, <-warmDone)
	require.NoError(t, <-secondWarmDone)
	require.Equal(t, int32(1), fixture.jwksHits.Load())
}

func TestDelegationVerifierWarmReturnsRefreshFailure(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	verifier := fixture.verifier()
	blocked := make(chan struct{})
	fixture.blockJWKS(blocked)

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	err := verifier.Warm(ctx)
	close(blocked)
	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestDelegationVerifierWarmRetriesTransientDiscoveryFailure(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	fixture.failDiscovery.Store(true)
	verifier := fixture.verifier()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, verifier.Warm(ctx))
	require.Equal(t, int32(1), fixture.jwksHits.Load())
}

func TestDelegationVerifierFreshCacheHitDoesNotWaitForRefreshLock(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	verifier := fixture.verifier()
	raw := fixture.token(t, nil)
	_, err := verifier.Verify(context.Background(), raw)
	require.NoError(t, err)

	verifier.refreshMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, verifyErr := verifier.Verify(context.Background(), raw)
		done <- verifyErr
	}()
	select {
	case err := <-done:
		verifier.refreshMu.Unlock()
		require.NoError(t, err)
	case <-time.After(250 * time.Millisecond):
		verifier.refreshMu.Unlock()
		t.Fatal("fresh cache hit waited for the refresh lock")
	}
}

func TestDelegationVerifierProactiveRefreshIsSingleFlightAndNonBlocking(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	verifier := fixture.verifier()
	now := time.Now().UTC().Truncate(time.Second)
	verifier.now = func() time.Time { return now }
	raw := fixture.token(t, nil)
	_, err := verifier.Verify(context.Background(), raw)
	require.NoError(t, err)
	require.Equal(t, int32(1), fixture.jwksHits.Load())

	refreshFinished := make(chan DelegationVerifierObservation, 1)
	verifier.SetObserver(func(observation DelegationVerifierObservation) {
		if observation.Stage == "jwks_refresh" {
			refreshFinished <- observation
		}
	})
	blocked := make(chan struct{})
	fixture.blockJWKS(blocked)
	now = now.Add(delegationKeyProactiveRefreshAge)

	const requests = 20
	var group sync.WaitGroup
	group.Add(requests)
	errorsFound := make(chan error, requests)
	for range requests {
		go func() {
			defer group.Done()
			_, verifyErr := verifier.Verify(context.Background(), raw)
			errorsFound <- verifyErr
		}()
	}
	verified := make(chan struct{})
	go func() {
		group.Wait()
		close(verified)
	}()
	select {
	case <-verified:
	case <-time.After(500 * time.Millisecond):
		close(blocked)
		t.Fatal("cached verifications waited for proactive JWKS refresh")
	}
	close(errorsFound)
	for verifyErr := range errorsFound {
		require.NoError(t, verifyErr)
	}
	require.Eventually(t, func() bool { return fixture.jwksHits.Load() == 2 }, time.Second, time.Millisecond)

	close(blocked)
	select {
	case observation := <-refreshFinished:
		require.Equal(t, "proactive", observation.Mode)
		require.Equal(t, "success", observation.Outcome)
	case <-time.After(time.Second):
		t.Fatal("proactive refresh did not finish")
	}
}

func TestDelegationVerifierUnknownRotatedKeyRefreshesSynchronously(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	verifier := fixture.verifier()
	now := time.Now().UTC().Truncate(time.Second)
	verifier.now = func() time.Time { return now }
	_, err := verifier.Verify(context.Background(), fixture.token(t, nil))
	require.NoError(t, err)
	require.Equal(t, int32(1), fixture.jwksHits.Load())

	fixture.kid = "rotated-delegation-key"
	now = now.Add(2 * time.Second)
	_, err = verifier.Verify(context.Background(), fixture.token(t, nil))
	require.NoError(t, err)
	require.Equal(t, int32(2), fixture.jwksHits.Load())
}

func TestDelegationVerifierCachedKeyWithinGraceDoesNotWaitForRefresh(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	verifier := fixture.verifier()
	now := time.Now().UTC().Truncate(time.Second)
	verifier.now = func() time.Time { return now }
	_, err := verifier.Verify(context.Background(), fixture.token(t, nil))
	require.NoError(t, err)

	refreshFinished := make(chan DelegationVerifierObservation, 1)
	verifier.SetObserver(func(observation DelegationVerifierObservation) {
		if observation.Stage == "jwks_refresh" {
			refreshFinished <- observation
		}
	})
	blocked := make(chan struct{})
	fixture.blockJWKS(blocked)
	now = now.Add(keyCacheLifetime + time.Second)

	started := time.Now()
	key, source, err := verifier.lookupKey(context.Background(), fixture.kid)
	require.NoError(t, err)
	require.NotNil(t, key)
	require.Equal(t, "stale", source)
	require.Less(t, time.Since(started), 250*time.Millisecond)
	require.Eventually(t, func() bool { return fixture.jwksHits.Load() == 2 }, time.Second, time.Millisecond)

	close(blocked)
	select {
	case observation := <-refreshFinished:
		require.Equal(t, "proactive", observation.Mode)
	case <-time.After(time.Second):
		t.Fatal("stale-key refresh did not finish")
	}
}

func TestDelegationVerifierFailsClosedAfterCachedKeyGrace(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	verifier := fixture.verifier()
	now := time.Now().UTC().Truncate(time.Second)
	verifier.now = func() time.Time { return now }
	raw := fixture.token(t, nil)
	_, err := verifier.Verify(context.Background(), raw)
	require.NoError(t, err)

	blocked := make(chan struct{})
	fixture.blockJWKS(blocked)
	verifier.client.Timeout = 25 * time.Millisecond
	now = now.Add(keyCacheOutageGrace + time.Second)
	_, source, err := verifier.lookupKey(context.Background(), fixture.kid)
	require.Error(t, err)
	require.Equal(t, "refresh", source)
	close(blocked)
}

func TestDelegationVerifierRejectsContractConfusion(t *testing.T) {
	fixture := newDelegationFixture(t)
	defer fixture.close()
	tests := map[string]func(jwt.MapClaims){
		"wrong authorizer": func(claims jwt.MapClaims) {
			details := claims["authorization_details"].([]any)
			details[0].(map[string]any)["authorizer_client_id"] = "taskmesh-authorizer"
		},
		"actor mismatch":  func(claims jwt.MapClaims) { claims["act"] = map[string]any{"sub": "another-client"} },
		"scope expansion": func(claims jwt.MapClaims) { claims["scope"] = "billmesh.billing billmesh.runtime" },
		"wrong context": func(claims jwt.MapClaims) {
			details := claims["authorization_details"].([]any)
			details[0].(map[string]any)["context"] = map[string]any{"type": "urn:other:context:v1", "org_id": "org-123"}
		},
		"unknown context field": func(claims jwt.MapClaims) {
			details := claims["authorization_details"].([]any)
			details[0].(map[string]any)["context"].(map[string]any)["tenant"] = "unregistered"
		},
		"unknown detail field": func(claims jwt.MapClaims) {
			details := claims["authorization_details"].([]any)
			details[0].(map[string]any)["application"] = "daybook"
		},
		"missing nbf":   func(claims jwt.MapClaims) { delete(claims, "nbf") },
		"long lifetime": func(claims jwt.MapClaims) { claims["exp"] = time.Now().Add(6 * time.Minute).Unix() },
		"multiple details": func(claims jwt.MapClaims) {
			detail := claims["authorization_details"].([]any)[0]
			claims["authorization_details"] = []any{detail, detail}
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := fixture.verifier().Verify(context.Background(), fixture.token(t, mutate))
			require.Error(t, err)
		})
	}
}
