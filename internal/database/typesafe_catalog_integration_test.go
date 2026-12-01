//go:build integration

package database

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/enjoydarts/cycrio/internal/ai"
	"github.com/enjoydarts/cycrio/internal/airuntime"
	"github.com/enjoydarts/cycrio/internal/credentials"
	"github.com/enjoydarts/cycrio/internal/modelcatalog"
	"github.com/enjoydarts/cycrio/internal/modelchanges"
	"github.com/enjoydarts/cycrio/internal/secretstore"
	"github.com/google/uuid"
)

func TestTypeSafeCatalogSelectionAndCallLedger(t *testing.T) {
	runtime, actor, config := runtimeFixture(t)
	ctx := context.Background()
	catalog := NewModelCatalogRepository(runtime.pool)
	list, err := catalog.List(ctx, modelcatalog.Filter{Provider: "typesafe", Limit: 100})
	if err != nil || list.Total != 1 {
		t.Fatal("missing fixed Jev seed", err)
	}
	fixed := list.Models[0]
	price := fixed.CurrentPrice
	if fixed.ModelID != "jev-1.14.0" || price == nil || price.SourceURL != "https://docs.typesafe.ai/models" || price.Rates["input"] != (modelcatalog.Rate{Amount: "0.000000042", Unit: "USD/token"}) || price.Rates["output"] != (modelcatalog.Rate{Amount: "0", Unit: "USD/token"}) {
		t.Fatal("wrong fixed model or initial official pricing")
	}
	var automatic bool
	var nextSync *string
	if err := runtime.pool.QueryRow(ctx, `SELECT automatic_enabled,next_sync_at::text FROM catalog_sync WHERE provider='typesafe'`).Scan(&automatic, &nextSync); err != nil || automatic || nextSync != nil {
		t.Fatal("TypeSafe catalog sync must wait for an administrator", err)
	}
	changes, err := NewCatalogChangesRepository(runtime.pool).List(ctx, modelchanges.Filter{Provider: "typesafe", Limit: 100})
	if err != nil || changes.Total != 1 || changes.Changes[0].SourceURL != price.SourceURL {
		t.Fatal("official seed is missing its catalog history", err)
	}
	lease := claimProvider(t, catalog, "typesafe")
	if err := catalog.ApplySync(ctx, "typesafe", lease, []modelcatalog.CatalogEntry{{Model: modelcatalog.Model{Provider: "typesafe", ModelID: "jev-latest", DisplayName: "Jev latest", RawMetadata: json.RawMessage(`{"name":"jev-latest"}`)}}}); err != nil {
		t.Fatal(err)
	}
	fixed, err = catalog.GetModel(ctx, fixed.ID)
	if err != nil || !fixed.Available || fixed.CurrentPrice == nil || fixed.CurrentPrice.ID != price.ID {
		t.Fatal("alias-only synchronization lost the fixed model or its price", err)
	}
	list, err = catalog.List(ctx, modelcatalog.Filter{Provider: "typesafe", Search: "jev-latest", Limit: 100})
	if err != nil || list.Total != 1 {
		t.Fatal("alias not recorded", err)
	}
	alias := list.Models[0]
	lease = claimProvider(t, catalog, "typesafe")
	if err := catalog.ApplySync(ctx, "typesafe", lease, []modelcatalog.CatalogEntry{
		{Model: modelcatalog.Model{Provider: "typesafe", ModelID: fixed.ModelID, DisplayName: fixed.DisplayName, RawMetadata: json.RawMessage(`{"name":"jev-1.14.0"}`)}},
		{Model: alias},
	}); err != nil {
		t.Fatal(err)
	}
	fixed, err = catalog.GetModel(ctx, fixed.ID)
	if err != nil || !fixed.Available || fixed.CurrentPrice == nil || fixed.CurrentPrice.ID != price.ID {
		t.Fatal("metadata-only synchronization lost the fixed model price", err)
	}
	history, err := catalog.Prices(ctx, fixed.ID)
	if err != nil || len(history) != 1 || history[0].ID != price.ID {
		t.Fatal("metadata-only synchronization changed price history", err)
	}
	hash, err := modelcatalog.PricingHash(history[0])
	if err != nil {
		t.Fatal(err)
	}
	var storedHash string
	if err := runtime.pool.QueryRow(ctx, `SELECT content_hash FROM catalog_prices WHERE id=$1`, price.ID).Scan(&storedHash); err != nil || hash != storedHash {
		t.Fatal("seeded price hash does not match the catalog representation", err)
	}
	current, err := catalog.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []modelcatalog.SettingsInput{
		{ExpectedVersion: current.Version, PrimaryModelID: alias.ID, SecondaryModelID: *current.SecondaryModelID},
		{ExpectedVersion: current.Version, PrimaryModelID: *current.PrimaryModelID, SecondaryModelID: fixed.ID},
	} {
		if _, err := catalog.SaveSettings(ctx, actor, input); !errors.Is(err, modelcatalog.ErrInvalid) {
			t.Fatal("invalid TypeSafe selection was accepted", err)
		}
	}
	selected, err := catalog.SaveSettings(ctx, actor, modelcatalog.SettingsInput{ExpectedVersion: current.Version, PrimaryModelID: fixed.ID, SecondaryModelID: *current.SecondaryModelID})
	if err != nil || selected.PrimaryPriceID == nil || *selected.PrimaryPriceID != price.ID {
		t.Fatal("failed to select fixed Jev and its price", err)
	}
	config.CatalogSettingsID = *selected.ID
	if _, err := runtime.SaveProfile(ctx, actor, config); !errors.Is(err, airuntime.ErrCredentialsRequired) {
		t.Fatal("runtime must require a TypeSafe credential", err)
	}
	keyringPath := filepath.Join(t.TempDir(), "keyring.json")
	if err := secretstore.Initialize(keyringPath); err != nil {
		t.Fatal(err)
	}
	keyring, err := secretstore.Load(keyringPath)
	if err != nil {
		t.Fatal(err)
	}
	service := credentials.NewService(NewCredentialRepository(runtime.pool), keyring)
	if _, err := service.Put(ctx, actor, "typesafe", 0, "dummy-typesafe-key"); err != nil {
		t.Fatal("register TypeSafe key", err)
	}
	credentialID, err := catalog.CurrentCredentialID(ctx, "typesafe")
	if err != nil {
		t.Fatal(err)
	}
	state, err := runtime.SaveProfile(ctx, actor, config)
	if err != nil || state.Draft == nil || state.Draft.Primary.Provider != "typesafe" || state.Draft.Primary.CredentialID != credentialID || state.Draft.Primary.Price == nil || state.Draft.Primary.Price.ID != price.ID {
		t.Fatal("runtime did not freeze the TypeSafe credential and price", err)
	}
	testInput := airuntime.TestInput{ExpectedVersion: state.Version, ProfileID: state.Draft.ID, RequestID: uuid.NewString()}
	if _, err := runtime.RequestTest(ctx, actor, testInput); !errors.Is(err, airuntime.ErrInvalid) {
		t.Fatal("TypeSafe test without explicit cost confirmation was accepted", err)
	}
	testInput.ConfirmTypeSafeTestCost = true
	run, err := runtime.RequestTest(ctx, actor, testInput)
	if err != nil {
		t.Fatal("confirmed TypeSafe test was not queued", err)
	}
	leases, err := runtime.Claim(ctx)
	if err != nil || len(leases) != 1 || leases[0].TestRunID != run.ID {
		t.Fatal("confirmed TypeSafe test lease missing", err)
	}
	if _, err := runtime.StartTest(ctx, leases[0]); err != nil {
		t.Fatal("confirmed TypeSafe test did not start", err)
	}
	call, err := runtime.BeginCall(ctx, airuntime.BeginCallInput{OperationID: run.ID, RunID: &run.ID, ProfileID: state.Draft.ID, Scope: "admin_test", InitiatedByUserID: &actor, Stage: "classification", AttemptNo: 1})
	if err != nil || call.Provider != "typesafe" || call.PriceID == nil || *call.PriceID != price.ID {
		t.Fatal("TypeSafe call ledger did not record its official price version", err)
	}
	usage := ai.Usage{Present: true, Valid: true, InputTokens: 2000, OrdinaryInputTokens: 2000, OutputTokens: 50}
	cost := ai.EstimateCost("typesafe", state.Draft.Primary.Price, usage)
	call, err = runtime.FinishCall(ctx, call.ID, airuntime.CallUpdate{Outcome: "success", Usage: usage, Cost: cost})
	if err != nil || call.Cost.Status != "estimated" || call.Cost.Amount == nil || *call.Cost.Amount != "0.000084" {
		t.Fatal("TypeSafe call ledger did not record the measured input cost", err)
	}
}

func TestTypeSafeCatalogMigrationRoundTrip(t *testing.T) {
	catalog, actor := catalogFixture(t)
	ctx := context.Background()
	migration := automationMigrationProvider(t, catalog.pool)
	if _, err := migration.DownTo(ctx, 53); err != nil {
		t.Fatal(err)
	}
	down, err := migration.DownTo(ctx, 52)
	if err != nil || len(down) != 1 || down[0].Source.Version != 53 || down[0].Direction != "down" || down[0].Error != nil {
		t.Fatal("expected only migration 53 to be reversed", down, err)
	}
	var count int
	if err := catalog.pool.QueryRow(ctx, `SELECT count(*) FROM model_catalog WHERE provider='typesafe'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("unused TypeSafe model seed was retained on downgrade", err)
	}
	up, err := migration.UpTo(ctx, 53)
	assertMigrationRange(t, up, err, 53, 53)
	if err := catalog.pool.QueryRow(ctx, `SELECT count(*) FROM model_catalog_changes WHERE provider='typesafe' AND kind='added'`).Scan(&count); err != nil || count != 1 {
		t.Fatal("TypeSafe catalog history was not recreated", err)
	}
	if _, err := catalog.RequestSync(ctx, actor, "typesafe"); err != nil {
		t.Fatal(err)
	}
	if _, err := migration.DownTo(ctx, 52); err == nil || !strings.Contains(err.Error(), "Cannot reverse TypeSafe catalog and credentials after use") {
		t.Fatal("downgrade must preserve used TypeSafe data", err)
	}
	var status string
	if err := catalog.pool.QueryRow(ctx, `SELECT status FROM catalog_sync WHERE provider='typesafe'`).Scan(&status); err != nil || status != "queued" {
		t.Fatal("rejected downgrade changed existing TypeSafe data", err)
	}
}
