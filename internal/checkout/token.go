package checkout

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	CheckoutTokenVersion     uint16 = 1
	checkoutTokenRandomBytes        = 32
	checkoutTokenMACBytes           = sha256.Size
)

var (
	ErrCheckoutTokenInvalid  = errors.New("checkout token is invalid")
	ErrCheckoutTokenExpired  = errors.New("checkout token is expired")
	ErrCheckoutTokenRevoked  = errors.New("checkout token is revoked")
	ErrCheckoutTokenReplaced = errors.New("checkout token was replaced")
)

// TokenBinding is trusted session ownership data. None of these fields are
// encoded into the opaque browser token.
type TokenBinding struct {
	Application string
	Environment string
	AccountID   uuid.UUID
	SessionID   uuid.UUID
	ExpiresAt   time.Time
	Version     uint16
}

func (b TokenBinding) Validate() error {
	if strings.TrimSpace(b.Application) == "" || strings.TrimSpace(b.Environment) == "" {
		return errors.New("checkout token binding requires application and environment")
	}
	if b.AccountID == uuid.Nil || b.SessionID == uuid.Nil {
		return errors.New("checkout token binding requires account and session")
	}
	if b.ExpiresAt.IsZero() || b.ExpiresAt.Location() != time.UTC {
		return errors.New("checkout token binding requires a UTC expiry")
	}
	if b.Version != CheckoutTokenVersion {
		return errors.New("checkout token binding has an unsupported version")
	}
	return nil
}

// TokenRecord is the persistence shape. It contains only a SHA-256 token hash
// and ownership/lifecycle fields; the raw bearer token is returned only once.
type TokenRecord struct {
	Hash           [sha256.Size]byte
	Binding        TokenBinding
	IssuedAt       time.Time
	RevokedAt      *time.Time
	ReplacedByHash *[sha256.Size]byte
}

type IssuedToken struct {
	Value  string
	Record TokenRecord
}

type TokenManager struct {
	key    []byte
	random io.Reader
	now    func() time.Time
}

func NewTokenManager(key []byte) (*TokenManager, error) {
	if len(key) < sha256.Size {
		return nil, errors.New("checkout token HMAC key must contain at least 256 bits")
	}
	return &TokenManager{key: append([]byte(nil), key...), random: rand.Reader, now: time.Now}, nil
}

func (m *TokenManager) Issue(binding TokenBinding) (IssuedToken, error) {
	if m == nil || len(m.key) < sha256.Size || m.random == nil || m.now == nil {
		return IssuedToken{}, errors.New("checkout token manager is not configured")
	}
	if err := binding.Validate(); err != nil {
		return IssuedToken{}, err
	}
	now := m.now().UTC()
	if !now.Before(binding.ExpiresAt) {
		return IssuedToken{}, errors.New("checkout token expiry must be in the future")
	}
	handle := make([]byte, checkoutTokenRandomBytes)
	if _, err := io.ReadFull(m.random, handle); err != nil {
		return IssuedToken{}, fmt.Errorf("generate checkout token: %w", err)
	}
	encodedHandle := base64.RawURLEncoding.EncodeToString(handle)
	prefix := fmt.Sprintf("v%d.%s", binding.Version, encodedHandle)
	mac := hmac.New(sha256.New, m.key)
	_, _ = mac.Write([]byte(prefix))
	value := prefix + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	hash := sha256.Sum256([]byte(value))
	return IssuedToken{
		Value: value,
		Record: TokenRecord{
			Hash: hash, Binding: binding, IssuedAt: now,
		},
	}, nil
}

func (m *TokenManager) Validate(value string, record TokenRecord, expected TokenBinding, at time.Time) error {
	if m == nil || len(m.key) < sha256.Size {
		return ErrCheckoutTokenInvalid
	}
	if err := authenticateToken(value, record.Binding.Version, m.key); err != nil {
		return ErrCheckoutTokenInvalid
	}
	presentedHash := sha256.Sum256([]byte(value))
	if subtle.ConstantTimeCompare(presentedHash[:], record.Hash[:]) != 1 {
		return ErrCheckoutTokenInvalid
	}
	if !sameTokenBinding(record.Binding, expected) || expected.Version != CheckoutTokenVersion {
		return ErrCheckoutTokenInvalid
	}
	if record.ReplacedByHash != nil {
		return ErrCheckoutTokenReplaced
	}
	if record.RevokedAt != nil {
		return ErrCheckoutTokenRevoked
	}
	if !at.UTC().Before(record.Binding.ExpiresAt) {
		return ErrCheckoutTokenExpired
	}
	return nil
}

func sameTokenBinding(left, right TokenBinding) bool {
	return left.Application == right.Application &&
		left.Environment == right.Environment &&
		left.AccountID == right.AccountID &&
		left.SessionID == right.SessionID &&
		left.Version == right.Version &&
		left.ExpiresAt.Equal(right.ExpiresAt)
}

// Replace revokes the old handle and issues a new token for the same binding.
// Replaying the old URL then returns ErrCheckoutTokenReplaced.
func (m *TokenManager) Replace(record *TokenRecord) (IssuedToken, error) {
	if record == nil {
		return IssuedToken{}, errors.New("checkout token record is required")
	}
	if record.RevokedAt != nil || record.ReplacedByHash != nil {
		return IssuedToken{}, errors.New("checkout token is already inactive")
	}
	var issued IssuedToken
	for attempt := 0; attempt < 3; attempt++ {
		candidate, err := m.Issue(record.Binding)
		if err != nil {
			return IssuedToken{}, err
		}
		if subtle.ConstantTimeCompare(candidate.Record.Hash[:], record.Hash[:]) != 1 {
			issued = candidate
			break
		}
	}
	if issued.Value == "" {
		return IssuedToken{}, errors.New("checkout token replacement collided with the active token")
	}
	now := m.now().UTC()
	record.RevokedAt = &now
	replacement := issued.Record.Hash
	record.ReplacedByHash = &replacement
	return issued, nil
}

func RevokeToken(record *TokenRecord, at time.Time) error {
	if record == nil {
		return errors.New("checkout token record is required")
	}
	if record.ReplacedByHash != nil {
		return ErrCheckoutTokenReplaced
	}
	when := at.UTC()
	record.RevokedAt = &when
	return nil
}

func authenticateToken(value string, version uint16, key []byte) error {
	parts := strings.Split(value, ".")
	if len(parts) != 3 || parts[0] != fmt.Sprintf("v%d", version) {
		return ErrCheckoutTokenInvalid
	}
	handle, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(handle) != checkoutTokenRandomBytes {
		return ErrCheckoutTokenInvalid
	}
	presentedMAC, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(presentedMAC) != checkoutTokenMACBytes {
		return ErrCheckoutTokenInvalid
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	if !hmac.Equal(presentedMAC, mac.Sum(nil)) {
		return ErrCheckoutTokenInvalid
	}
	return nil
}
