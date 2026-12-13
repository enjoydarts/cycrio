//go:build integration

package database

import (
	"context"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/subscriptions"
)

func TestSubscriptionLogoDomainPersistsAndCanBeCleared(t *testing.T) {
	f := processingSetup(t)
	ctx := context.Background()
	r := NewSubscriptionRepository(f.runtime.pool)
	in := subscriptionInput()
	domain := " WWW.Example.COM. "
	in.LogoDomain = &domain
	nextBillingDate := "2026-12-20"
	in.NextBillingDate = &nextBillingDate
	s, err := r.Create(ctx, f.owner, in)
	if err != nil || s.LogoDomain == nil || *s.LogoDomain != "www.example.com" {
		t.Fatal(s, err)
	}

	page, err := r.List(ctx, f.owner, subscriptions.Filter{Limit: 20})
	if err != nil || len(page.Subscriptions) != 1 || page.Subscriptions[0].LogoDomain == nil || *page.Subscriptions[0].LogoDomain != "www.example.com" {
		t.Fatal(page, err)
	}
	overview, err := NewOverviewRepository(f.runtime.pool, func() time.Time {
		return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	}).Read(ctx, f.owner)
	if err != nil || len(overview.Upcoming) != 1 || overview.Upcoming[0].LogoDomain == nil || *overview.Upcoming[0].LogoDomain != "www.example.com" {
		t.Fatal(overview, err)
	}

	updated, err := r.Update(ctx, f.owner, s.ID, subscriptions.UpdateInput{
		Values: s.Values, ExpectedVersion: 1, Confirmed: true,
	})
	if err != nil || updated.LogoDomain == nil || *updated.LogoDomain != "www.example.com" {
		t.Fatal(updated, err)
	}

	clearValues := s.Values
	clearValues.LogoDomain = nil
	updated, err = r.Update(ctx, f.owner, s.ID, subscriptions.UpdateInput{
		Values: clearValues, ExpectedVersion: 2, Confirmed: true, LogoDomainExplicit: true,
	})
	if err != nil || updated.LogoDomain != nil {
		t.Fatal(updated, err)
	}
	if _, err = r.Get(ctx, f.other, s.ID); err != subscriptions.ErrNotFound {
		t.Fatal("logo domain must remain owner-scoped", err)
	}

	legacyInput := subscriptionInput()
	legacy, err := r.Create(ctx, f.owner, legacyInput)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.runtime.pool.Exec(ctx, `UPDATE subscriptions SET request_doc=request_doc-'logo_domain' WHERE owner_id=$1 AND id=$2`, f.owner, legacy.ID); err != nil {
		t.Fatal(err)
	}
	replayed, err := r.Create(ctx, f.owner, legacyInput)
	if err != nil || replayed.ID != legacy.ID {
		t.Fatal("legacy create replay should remain idempotent", replayed.ID, legacy.ID, err)
	}
}
