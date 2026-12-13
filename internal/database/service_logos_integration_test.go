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
}

func (p *logoProviderFixture) Lookup(_ context.Context, domain string) (externallogos.Logo, error) {
	p.domains = append(p.domains, domain)
	return externallogos.Logo{Bytes: []byte("synthetic raster fixture"), ContentType: "image/webp"}, nil
}

func (p *logoProviderFixture) Search(context.Context, string) ([]externallogos.Candidate, error) {
	return nil, nil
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
