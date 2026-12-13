// Package credentials manages platform-owned provider credentials.
package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/enjoydarts/cycrio/internal/diagnostics"
	"math"
	"strings"
	"time"

	"github.com/enjoydarts/cycrio/internal/healthchecks"
	"github.com/enjoydarts/cycrio/internal/pushnotifications"
	"github.com/enjoydarts/cycrio/internal/secretstore"
	"github.com/enjoydarts/cycrio/internal/telemetry"
	"github.com/google/uuid"
)

const (
	ProviderTypeSafe = "typesafe"
	ProviderLogoDev  = "logo_dev"
)

var (
	ErrInvalid     = errors.New("invalid credential request")
	ErrConflict    = errors.New("credential version conflict")
	ErrUnavailable = errors.New("credential service unavailable")
	ErrNotFound    = errors.New("credential not found")
)

type Summary struct {
	Provider  string     `json:"provider"`
	State     string     `json:"state"`
	Version   int64      `json:"version"`
	UpdatedAt *time.Time `json:"updated_at"`
}
type AuditEntry struct {
	ID        string    `json:"id"`
	ActorID   string    `json:"actor_id"`
	Action    string    `json:"action"`
	Provider  string    `json:"provider"`
	Version   int64     `json:"version"`
	Outcome   string    `json:"outcome"`
	CreatedAt time.Time `json:"created_at"`
}

// CredentialVersion is internal storage data and must never be serialized.
type CredentialVersion struct {
	ID       string               `json:"-"`
	Provider string               `json:"-"`
	Version  int64                `json:"-"`
	Envelope secretstore.Envelope `json:"-"`
	// OneSignalAppIDは端末失効の判定だけに使う内部入力。秘密本文から設定する。
	OneSignalAppID string `json:"-"`
}
type Repository interface {
	List(context.Context) ([]Summary, error)
	Put(context.Context, string, int64, CredentialVersion) (Summary, error)
	Disable(context.Context, string, string, int64) (Summary, error)
	Audit(context.Context) ([]AuditEntry, error)
	Resolve(context.Context, string) (CredentialVersion, error)
	HasEncryptedCredentials(context.Context) (bool, error)
}
type Service struct {
	repository Repository
	keyring    *secretstore.Keyring
}

func NewService(repository Repository, keyring *secretstore.Keyring) *Service {
	return &Service{repository: repository, keyring: keyring}
}
func validProvider(provider string) bool {
	switch provider {
	case "liquid", ProviderTypeSafe, "openrouter", "openai", "anthropic", "resend", "clerk_backend", "clerk_webhook", "resend_webhook", "gmail_oauth", "gmail_mcp_oauth", "outlook_oauth", "healthchecks", "posthog", "onesignal", ProviderLogoDev:
		return true
	}
	return false
}
func validRequest(actor, provider string, expected int64) bool {
	_, err := uuid.Parse(actor)
	return err == nil && validProvider(provider) && expected >= 0 && expected < math.MaxInt64
}
func safeError(err error) error {
	if err == nil {
		return nil
	}
	for _, known := range []error{ErrInvalid, ErrConflict, ErrNotFound} {
		if errors.Is(err, known) {
			return known
		}
	}
	return diagnostics.Wrap(ErrUnavailable, err)
}
func credentialAAD(v CredentialVersion) []byte {
	data, _ := json.Marshal(struct {
		Owner    string
		Purpose  string
		Provider string
		ID       string
		Revision int64
	}{"platform", "provider-api-key/v1", v.Provider, v.ID, v.Version})
	return data
}
func (s *Service) List(ctx context.Context) ([]Summary, error) {
	items, err := s.repository.List(ctx)
	if err != nil {
		return nil, safeError(err)
	}
	if items == nil {
		items = []Summary{}
	}
	return items, nil
}
func (s *Service) Put(ctx context.Context, actor, provider string, expected int64, secret string) (Summary, error) {
	if provider == "onesignal" {
		var err error
		secret, err = pushnotifications.NormalizeCredential(secret)
		if err != nil {
			return Summary{}, ErrInvalid
		}
	}
	if provider == "posthog" {
		if _, err := telemetry.ParseConfig([]byte(secret)); err != nil {
			return Summary{}, ErrInvalid
		}
	}
	if provider == "healthchecks" && !healthchecks.ValidPingURL(secret) {
		return Summary{}, ErrInvalid
	}
	if provider == ProviderLogoDev && !strings.HasPrefix(secret, "sk_") {
		return Summary{}, ErrInvalid
	}
	limit := 4096
	if provider == "onesignal" {
		limit = 32 * 1024
	}
	if !validRequest(actor, provider, expected) || len(secret) < 8 || len(secret) > limit {
		return Summary{}, ErrInvalid
	}
	for i := range len(secret) {
		if secret[i] < 33 || secret[i] > 126 {
			return Summary{}, ErrInvalid
		}
	}
	v := CredentialVersion{ID: uuid.NewString(), Provider: provider, Version: expected + 1}
	if provider == "onesignal" {
		configuration, err := pushnotifications.ParseCredential([]byte(secret))
		if err != nil {
			return Summary{}, ErrInvalid
		}
		v.OneSignalAppID = configuration.AppID
	}
	envelope, err := s.keyring.Seal([]byte(secret), credentialAAD(v))
	if err != nil {
		return Summary{}, diagnostics.Wrap(ErrUnavailable, err)
	}
	v.Envelope = envelope
	summary, err := s.repository.Put(ctx, actor, expected, v)
	return summary, safeError(err)
}
func (s *Service) Disable(ctx context.Context, actor, provider string, expected int64) (Summary, error) {
	if !validRequest(actor, provider, expected) {
		return Summary{}, ErrInvalid
	}
	summary, err := s.repository.Disable(ctx, actor, provider, expected)
	return summary, safeError(err)
}
func (s *Service) Audit(ctx context.Context) ([]AuditEntry, error) {
	items, err := s.repository.Audit(ctx)
	if err != nil {
		return nil, safeError(err)
	}
	if items == nil {
		items = []AuditEntry{}
	}
	return items, nil
}
func (s *Service) Resolve(ctx context.Context, id string) ([]byte, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, ErrInvalid
	}
	v, err := s.repository.Resolve(ctx, id)
	if err != nil {
		return nil, safeError(err)
	}
	return OpenVersion(s.keyring, v)
}

// OpenVersion decrypts metadata read by an authorized caller in its own
// transaction, so dispatch need not acquire another database connection.
func OpenVersion(keyring *secretstore.Keyring, v CredentialVersion) ([]byte, error) {
	plain, err := keyring.Open(v.Envelope, credentialAAD(v))
	if err != nil {
		return nil, diagnostics.Wrap(ErrUnavailable, err)
	}
	return plain, nil
}
