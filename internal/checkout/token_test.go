package checkout

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCheckoutTokenIsOpaqueAuthenticatedAndHashOnlyAtRest(t *testing.T) {
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	manager := testTokenManager(t, now, bytes.Repeat([]byte{0x42}, checkoutTokenRandomBytes))
	binding := testTokenBinding(now)
	issued, err := manager.Issue(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Validate(issued.Value, issued.Record, binding, now); err != nil {
		t.Fatal(err)
	}
	if len(issued.Record.Hash) != sha256.Size || issued.Record.Hash != sha256.Sum256([]byte(issued.Value)) {
		t.Fatal("persisted token hash does not match the one-time bearer value")
	}
	for _, semantic := range []string{
		binding.Application, binding.Environment, binding.AccountID.String(), binding.SessionID.String(),
		"purpose=credit_pack_purchase", "provider=razorpay", "amount_minor=500", "currency=INR",
	} {
		if strings.Contains(issued.Value, semantic) {
			t.Fatalf("opaque token exposed semantic value %q: %s", semantic, issued.Value)
		}
	}
	rawRecord, err := json.Marshal(issued.Record)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawRecord), issued.Value) {
		t.Fatal("persistence record contains the raw checkout token")
	}

	replacement := "A"
	if strings.HasSuffix(issued.Value, replacement) {
		replacement = "B"
	}
	tampered := issued.Value[:len(issued.Value)-1] + replacement
	if !errors.Is(manager.Validate(tampered, issued.Record, binding, now), ErrCheckoutTokenInvalid) {
		t.Fatal("tampered token was accepted")
	}
}

func TestCheckoutTokenRejectsExpiredRevokedReplayedEnumeratedAndCrossTenantUse(t *testing.T) {
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	manager := testTokenManager(t, now, bytes.Repeat([]byte{0x24}, checkoutTokenRandomBytes*8))
	binding := testTokenBinding(now)

	t.Run("expired", func(t *testing.T) {
		issued, err := manager.Issue(binding)
		if err != nil {
			t.Fatal(err)
		}
		if !errors.Is(manager.Validate(issued.Value, issued.Record, binding, binding.ExpiresAt), ErrCheckoutTokenExpired) {
			t.Fatal("expired token was accepted")
		}
	})

	t.Run("revoked", func(t *testing.T) {
		issued, err := manager.Issue(binding)
		if err != nil {
			t.Fatal(err)
		}
		if err := RevokeToken(&issued.Record, now); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(manager.Validate(issued.Value, issued.Record, binding, now), ErrCheckoutTokenRevoked) {
			t.Fatal("revoked token was accepted")
		}
	})

	t.Run("replayed after replacement", func(t *testing.T) {
		random := append(bytes.Repeat([]byte{0x18}, checkoutTokenRandomBytes), bytes.Repeat([]byte{0x19}, checkoutTokenRandomBytes)...)
		manager := testTokenManager(t, now, random)
		original, err := manager.Issue(binding)
		if err != nil {
			t.Fatal(err)
		}
		replacement, err := manager.Replace(&original.Record)
		if err != nil {
			t.Fatal(err)
		}
		if !errors.Is(manager.Validate(original.Value, original.Record, binding, now), ErrCheckoutTokenReplaced) {
			t.Fatal("replaced token replay was accepted")
		}
		if replacement.Value == original.Value {
			t.Fatal("replacement reused the original bearer token")
		}
		if err := manager.Validate(replacement.Value, replacement.Record, binding, now); err != nil {
			t.Fatalf("replacement token is unusable: %v", err)
		}
	})

	t.Run("enumerated", func(t *testing.T) {
		issued, err := manager.Issue(binding)
		if err != nil {
			t.Fatal(err)
		}
		guessedManager := testTokenManager(t, now, bytes.Repeat([]byte{0x25}, checkoutTokenRandomBytes))
		guessed, err := guessedManager.Issue(binding)
		if err != nil {
			t.Fatal(err)
		}
		if !errors.Is(manager.Validate(guessed.Value, issued.Record, binding, now), ErrCheckoutTokenInvalid) {
			t.Fatal("enumerated valid-format token was accepted for another session record")
		}
	})

	t.Run("cross tenant", func(t *testing.T) {
		issued, err := manager.Issue(binding)
		if err != nil {
			t.Fatal(err)
		}
		for name, mutate := range map[string]func(*TokenBinding){
			"application": func(value *TokenBinding) { value.Application = "other" },
			"environment": func(value *TokenBinding) { value.Environment = "staging" },
			"account":     func(value *TokenBinding) { value.AccountID = uuid.New() },
			"session":     func(value *TokenBinding) { value.SessionID = uuid.New() },
			"expiry":      func(value *TokenBinding) { value.ExpiresAt = value.ExpiresAt.Add(time.Second) },
			"version":     func(value *TokenBinding) { value.Version++ },
		} {
			t.Run(name, func(t *testing.T) {
				expected := binding
				mutate(&expected)
				if !errors.Is(manager.Validate(issued.Value, issued.Record, expected, now), ErrCheckoutTokenInvalid) {
					t.Fatalf("token crossed %s binding", name)
				}
			})
		}
	})
}

func TestCheckoutTokenFormatIsStrictAndFixedLength(t *testing.T) {
	valid := "v1." + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, checkoutTokenRandomBytes))
	if err := ValidateTokenFormat(valid, CheckoutTokenVersion); err != nil {
		t.Fatalf("valid opaque token was rejected: %v", err)
	}
	for _, candidate := range []string{
		"", "v1", "v2." + strings.TrimPrefix(valid, "v1."), "v1.short",
		valid + "A", valid + ".extra", "v1." + strings.Repeat("!", 43),
	} {
		if !errors.Is(ValidateTokenFormat(candidate, CheckoutTokenVersion), ErrCheckoutTokenInvalid) {
			t.Fatalf("malformed checkout token was accepted: %q", candidate)
		}
	}
}

func testTokenManager(t *testing.T, now time.Time, random []byte) *TokenManager {
	t.Helper()
	manager := NewTokenManager()
	manager.random = bytes.NewReader(random)
	manager.now = func() time.Time { return now }
	return manager
}

func testTokenBinding(now time.Time) TokenBinding {
	return TokenBinding{
		Application: "daybook", Environment: "production",
		AccountID: uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"),
		SessionID: uuid.MustParse("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"),
		ExpiresAt: now.Add(30 * time.Minute), Version: CheckoutTokenVersion,
	}
}
