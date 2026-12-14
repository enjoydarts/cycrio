//go:build integration

package database

import (
	"context"
	"errors"
	"testing"

	"github.com/enjoydarts/cycrio/internal/externallogos"
)

type logoProviderFixture struct {
	domains []string
	queries []string
}

func (p *logoProviderFixture) Lookup(_ context.Context, domain string) (externallogos.Logo, error) {
	p.domains = append(p.domains, domain)
	return externallogos.Logo{Bytes: []byte("synthetic raster fixture"), ContentType: "image/webp"}, nil
}

func (p *logoProviderFixture) Search(_ context.Context, name string) ([]externallogos.Candidate, error) {
	p.queries = append(p.queries, name)
	return []externallogos.Candidate{{Name: "Example", Domain: "example.com"}}, nil
}

func TestServiceLogoAutomaticSearchRequiresOwnerOptIn(t *testing.T) {
	store, pool := testStore(t)
	ctx := context.Background()
	owner, err := store.AllowIdentity(ctx, "https://clerk.test.example", "logo_search_owner", false)
	if err != nil {
		t.Fatal(err)
	}
	provider := &logoProviderFixture{}
	logos := NewServiceLogoRepository(pool, nil)
	logos.provider = provider
	candidates, err := logos.Search(ctx, owner.ID, "Example", true)
	if err != nil || len(candidates) != 0 || len(provider.queries) != 0 {
		t.Fatal("default-off automatic search reached provider", candidates, err, provider.queries)
	}
	candidates, err = logos.Search(ctx, owner.ID, "Example", false)
	if err != nil || len(candidates) != 1 || len(provider.queries) != 1 {
		t.Fatal("explicit manual search was blocked", candidates, err, provider.queries)
	}
	if err = logos.SaveLogoSearchPreference(ctx, owner.ID, true); err != nil {
		t.Fatal(err)
	}
	enabled, err := logos.LogoSearchPreference(ctx, owner.ID)
	if err != nil || !enabled {
		t.Fatal("opt-in was not persisted", enabled, err)
	}
	candidates, err = logos.Search(ctx, owner.ID, "Example", true)
	if err != nil || len(candidates) != 1 || len(provider.queries) != 2 {
		t.Fatal("opted-in automatic search was blocked", candidates, err, provider.queries)
	}
}

func TestServiceLogoPreferenceMigrationProtectsSavedConsent(t *testing.T) {
	store, pool := testStore(t)
	ctx := context.Background()
	owner, err := store.AllowIdentity(ctx, "https://clerk.test.example", "logo_migration_owner", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO user_logo_preferences(owner_id,automatic_search) VALUES($1,true)`, owner.ID); err != nil {
		t.Fatal(err)
	}
	provider := automationMigrationProvider(t, pool)
	if _, err = provider.DownTo(ctx, 59); err == nil {
		t.Fatal("migration discarded a saved search preference")
	}
	var enabled bool
	if err = pool.QueryRow(ctx, `SELECT automatic_search FROM user_logo_preferences WHERE owner_id=$1`, owner.ID).Scan(&enabled); err != nil || !enabled {
		t.Fatal("preference did not survive rejected downgrade", enabled, err)
	}
}

func TestServiceLogoCacheAndSubscriptionOwnership(t *testing.T) {
	store, pool := testStore(t)
	ctx := context.Background()
	owner, err := store.AllowIdentity(ctx, "https://clerk.test.example", "logo_owner", false)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.AllowIdentity(ctx, "https://clerk.test.example", "logo_other", false)
	if err != nil {
		t.Fatal(err)
	}
	input := subscriptionInput()
	domain := "custom-brand.example.com"
	input.LogoDomain = &domain
	subscriptions := NewSubscriptionRepository(pool)
	contract, err := subscriptions.Create(ctx, owner.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	provider := &logoProviderFixture{}
	logos := NewServiceLogoRepository(pool, nil)
	logos.provider = provider
	if _, err = logos.Logo(ctx, other.ID, contract.ID); !errors.Is(err, externallogos.ErrNotFound) || len(provider.domains) != 0 {
		t.Fatal("another owner could reach the provider", err, provider.domains)
	}
	logo, err := logos.Logo(ctx, owner.ID, contract.ID)
	if err != nil || len(logo.Bytes) == 0 || len(provider.domains) != 1 || provider.domains[0] != domain {
		t.Fatal("owned logo did not resolve", logo, err, provider.domains)
	}
	restarted := NewServiceLogoRepository(pool, nil)
	restartedProvider := &logoProviderFixture{}
	restarted.provider = restartedProvider
	fromCache, err := restarted.Logo(ctx, owner.ID, contract.ID)
	if err != nil || string(fromCache.Bytes) != string(logo.Bytes) || len(restartedProvider.domains) != 0 {
		t.Fatal("cached image was not reused", fromCache, err)
	}
	input = subscriptionInput()
	input.Service = "Netflix"
	input.LogoDomain = &domain
	builtIn, err := subscriptions.Create(ctx, owner.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = logos.Logo(ctx, owner.ID, builtIn.ID); !errors.Is(err, externallogos.ErrNotFound) || len(provider.domains) != 1 {
		t.Fatal("bundle logo triggered an external resolution", err, provider.domains)
	}
}
