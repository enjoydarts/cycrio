package database

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/enjoydarts/cycrio/internal/credentials"
	"github.com/enjoydarts/cycrio/internal/externallogos"
	"github.com/enjoydarts/cycrio/internal/secretstore"
	"github.com/enjoydarts/cycrio/internal/servicelogos"
	"github.com/enjoydarts/cycrio/internal/subscriptions"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const maxCachedLogoBytes = 256 << 10

type externalLogoProvider interface {
	Lookup(context.Context, string) (externallogos.Logo, error)
	Search(context.Context, string) ([]externallogos.Candidate, error)
}

type ServiceLogoRepository struct {
	pool     *pgxpool.Pool
	provider externalLogoProvider
	ops      chan struct{}
}

func NewServiceLogoRepository(pool *pgxpool.Pool, keyring *secretstore.Keyring) *ServiceLogoRepository {
	client := externallogos.NewClient(func(ctx context.Context) (string, error) {
		var v credentials.CredentialVersion
		err := pool.QueryRow(ctx, `SELECT v.id,v.provider,v.version,v.key_id,v.ciphertext
		 FROM provider_credentials p JOIN credential_versions v ON v.provider=p.provider AND v.state='active'
		 WHERE p.provider=$1 AND p.state='configured'`, credentials.ProviderLogoDev).Scan(&v.ID, &v.Provider, &v.Version, &v.Envelope.KeyID, &v.Envelope.Ciphertext)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", externallogos.ErrNotConfigured
		}
		if err != nil {
			return "", externallogos.ErrUnavailable
		}
		secret, err := credentials.OpenVersion(keyring, v)
		return string(secret), err
	}, nil)
	return &ServiceLogoRepository{pool: pool, provider: client, ops: make(chan struct{}, 4)}
}

func (r *ServiceLogoRepository) withOperation(ctx context.Context, owner string, run func(context.Context) error) error {
	// Cache misses use a dedicated database connection for the erasure fence.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case r.ops <- struct{}{}:
		defer func() { <-r.ops }()
		return WithUserOperation(ctx, r.pool, owner, run)
	}
}

func (r *ServiceLogoRepository) Logo(ctx context.Context, owner, id string) (logo externallogos.Logo, err error) {
	if !subscriptions.ValidID(owner) || !subscriptions.ValidID(id) {
		return logo, externallogos.ErrNotFound
	}
	domain, err := r.logoDomain(ctx, owner, id)
	if err != nil {
		return logo, err
	}
	key := sha256.Sum256([]byte(domain))
	logo, err = r.cachedLogo(ctx, key[:])
	if !errors.Is(err, pgx.ErrNoRows) {
		return logo, err
	}
	err = r.withOperation(ctx, owner, func(ctx context.Context) error {
		current, queryErr := r.logoDomain(ctx, owner, id)
		if queryErr != nil {
			return queryErr
		}
		if current != domain {
			return externallogos.ErrNotFound
		}
		logo, queryErr = r.fetchLogo(ctx, domain, key[:])
		return queryErr
	})
	if err == nil && len(logo.Bytes) == 0 {
		err = externallogos.ErrNotFound
	}
	return logo, err
}

func (r *ServiceLogoRepository) logoDomain(ctx context.Context, owner, id string) (string, error) {
	var service string
	var domain *string
	err := r.pool.QueryRow(ctx, `SELECT s.service,s.logo_domain FROM subscriptions s JOIN users u ON u.id=s.owner_id AND u.state='active'
	 WHERE s.owner_id=$1 AND s.id=$2 AND s.deleted_at IS NULL`, owner, id).Scan(&service, &domain)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", externallogos.ErrNotFound
	}
	if err != nil {
		return "", externallogos.ErrUnavailable
	}
	if domain == nil || servicelogos.Resolve(service) != "" || servicelogos.Resolve(*domain) != "" {
		return "", externallogos.ErrNotFound
	}
	return *domain, nil
}

func (r *ServiceLogoRepository) cachedLogo(ctx context.Context, key []byte) (externallogos.Logo, error) {
	var logo externallogos.Logo
	err := r.pool.QueryRow(ctx, `SELECT image,content_type FROM external_service_logos WHERE domain_hash=$1 AND expires_at>now()`, key).Scan(&logo.Bytes, &logo.ContentType)
	return logo, err
}

func (r *ServiceLogoRepository) fetchLogo(ctx context.Context, domain string, key []byte) (externallogos.Logo, error) {
	logo, err := r.provider.Lookup(ctx, domain)
	if err != nil {
		return logo, err
	}
	if len(logo.Bytes) == 0 || len(logo.Bytes) > maxCachedLogoBytes || (logo.ContentType != "image/webp" && logo.ContentType != "image/png") {
		return externallogos.Logo{}, externallogos.ErrUnavailable
	}
	// Cache writes are best-effort so a validated image can still be displayed.
	_, _ = r.pool.Exec(ctx, `INSERT INTO external_service_logos(domain_hash,image,content_type,expires_at) VALUES ($1,$2,$3,$4)
	 ON CONFLICT(domain_hash) DO UPDATE SET image=EXCLUDED.image,content_type=EXCLUDED.content_type,expires_at=EXCLUDED.expires_at
	 WHERE external_service_logos.expires_at<=now()`, key, logo.Bytes, logo.ContentType, time.Now().Add(30*24*time.Hour))
	_, _ = r.pool.Exec(ctx, `DELETE FROM external_service_logos WHERE expires_at<=now()`)
	return logo, nil
}

func (r *ServiceLogoRepository) LogoSearchPreference(ctx context.Context, owner string) (enabled bool, err error) {
	err = WithUserOperation(ctx, r.pool, owner, func(ctx context.Context) error {
		queryErr := r.pool.QueryRow(ctx, `SELECT automatic_search FROM user_logo_preferences WHERE owner_id=$1`, owner).Scan(&enabled)
		if errors.Is(queryErr, pgx.ErrNoRows) {
			enabled = false
			return nil
		}
		return queryErr
	})
	return enabled, err
}

func (r *ServiceLogoRepository) SaveLogoSearchPreference(ctx context.Context, owner string, enabled bool) error {
	return WithUserOperation(ctx, r.pool, owner, func(ctx context.Context) error {
		_, err := r.pool.Exec(ctx, `INSERT INTO user_logo_preferences(owner_id,automatic_search) VALUES($1,$2) ON CONFLICT(owner_id) DO UPDATE SET automatic_search=EXCLUDED.automatic_search`, owner, enabled)
		return err
	})
}

func (r *ServiceLogoRepository) Search(ctx context.Context, owner, name string, automatic bool) (candidates []externallogos.Candidate, err error) {
	err = r.withOperation(ctx, owner, func(ctx context.Context) error {
		if automatic {
			var enabled bool
			queryErr := r.pool.QueryRow(ctx, `SELECT automatic_search FROM user_logo_preferences WHERE owner_id=$1`, owner).Scan(&enabled)
			if errors.Is(queryErr, pgx.ErrNoRows) || (queryErr == nil && !enabled) {
				candidates = []externallogos.Candidate{}
				return nil
			}
			if queryErr != nil {
				return queryErr
			}
		}
		candidates, err = r.provider.Search(ctx, name)
		return err
	})
	return candidates, err
}
