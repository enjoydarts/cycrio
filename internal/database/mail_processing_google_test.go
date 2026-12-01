//go:build integration

package database

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/airuntime"
	"github.com/enjoydarts/cycrio/internal/credentials"
	"github.com/enjoydarts/cycrio/internal/mailprocessing"
	"github.com/enjoydarts/cycrio/internal/modelcatalog"
	"github.com/enjoydarts/cycrio/internal/secretstore"
	"github.com/google/uuid"
)

func TestGmailWithLegacyPolicyCannotQueueOrStartAnalysis(t *testing.T) {
	ctx := context.Background()
	f := processingSetup(t)
	f.add(t, 1)
	if _, err := f.repo.Request(ctx, f.owner, f.account, f.in); err != nil {
		t.Fatal(err)
	}
	lease, _ := f.start(t)
	if _, err := f.runtime.pool.Exec(ctx, `UPDATE mail_accounts SET provider='gmail' WHERE id=$1`, f.account); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.BeginCall(ctx, lease, "classification"); !errors.Is(err, mailprocessing.ErrNotFound) {
		t.Fatalf("in-flight work with a legacy profile passed the sending gate: %v", err)
	}
	preview, err := f.repo.Preview(ctx, f.owner, f.account)
	if err != nil || preview.Ready || preview.BlockedReason != "gmail_ai_eligibility_required" {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	var count int
	if err = f.runtime.pool.QueryRow(ctx, `SELECT count(*) FROM ai_calls WHERE consuming_user_id=$1`, f.owner).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unauthorized call markers: %d, %v", count, err)
	}
}

func gmailProcessingRuntime(t *testing.T) (*AIRuntimeRepository, string, airuntime.ConfigInput) {
	t.Helper()
	ctx := context.Background()
	routes, runtime, admin, config, _ := routeFixture(t)
	route := refreshRoutes(t, routes, admin)
	catalog := NewModelCatalogRepository(runtime.pool)
	settings, err := catalog.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := catalog.List(ctx, modelcatalog.Filter{Provider: modelcatalog.TypeSafeProvider, Limit: 5})
	if err != nil || len(fixed.Models) != 1 {
		t.Fatal(fixed, err)
	}
	settings, err = catalog.SaveSettings(ctx, admin, modelcatalog.SettingsInput{ExpectedVersion: settings.Version, PrimaryModelID: fixed.Models[0].ID, SecondaryModelID: *settings.SecondaryModelID})
	if err != nil {
		t.Fatal(err)
	}
	config.CatalogSettingsID, config.RouteID = *settings.ID, route.ID
	registerTypeSafeFixture(t, runtime, admin, 0)
	return runtime, admin, config
}

func registerTypeSafeFixture(t *testing.T, runtime *AIRuntimeRepository, admin string, expected int64) {
	t.Helper()
	_, err := NewCredentialRepository(runtime.pool).Put(t.Context(), admin, expected, credentials.CredentialVersion{ID: uuid.NewString(), Provider: modelcatalog.TypeSafeProvider, Version: expected + 1, Envelope: secretstore.Envelope{KeyID: "synthetic", Ciphertext: []byte("synthetic")}})
	if err != nil {
		t.Fatal(err)
	}
}

func processingForAPIProvider(t *testing.T, provider string) processingFixture {
	t.Helper()
	if provider != "gmail" {
		return processingSetup(t)
	}
	runtime, admin, config := gmailProcessingRuntime(t)
	f := processingSetupRuntime(t, false, runtime, admin, config)
	if _, err := runtime.pool.Exec(t.Context(), `UPDATE mail_accounts SET provider='gmail' WHERE id=$1`, f.account); err != nil {
		t.Fatal(err)
	}
	bindSyntheticGmailMCP(t, f)
	return f
}

func allowGmailFixture(t *testing.T, f processingFixture, provider string, policyVersion int64) {
	t.Helper()
	if provider != "gmail" {
		return
	}
	expires := time.Now().UTC().Add(time.Hour)
	confirmed, err := f.repo.SaveGmailEligibility(t.Context(), f.admin, mailprocessing.GmailEligibilityInput{ProfileID: f.in.ProfileID, PolicyVersion: policyVersion, Enabled: true, OrganizationID: "synthetic-org", PrimaryEvidence: "review-1", SecondaryEvidence: "review-2", PrimaryConfirmed: true, SecondaryConfirmed: true, ExpiresAt: &expires})
	if err != nil || !confirmed.Eligible {
		t.Fatal(confirmed, err)
	}
}

func TestGmailEligibilityIsBoundToPolicyRouteAndCurrentCredential(t *testing.T) {
	ctx := context.Background()
	runtime, admin, config := gmailProcessingRuntime(t)
	state, err := runtime.SaveProfile(ctx, admin, config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = runtime.pool.Exec(ctx, `UPDATE ai_runtime_settings SET active_id=$1 WHERE singleton`, state.Draft.ID); err != nil {
		t.Fatal(err)
	}
	repo := NewMailProcessingRepository(runtime.pool)
	policy := mailprocessing.PolicyInput{ProfileID: state.Draft.ID, Enabled: true, PrimaryRetention: "synthetic contracted primary retention", SecondaryRetention: "synthetic contracted secondary retention", PrimaryConfirmed: true, SecondaryConfirmed: true}
	if _, err = repo.SavePolicy(ctx, admin, policy); err != nil {
		t.Fatal(err)
	}
	check := func(allowed bool) {
		t.Helper()
		value, err := repo.ReadGmailEligibility(ctx, admin)
		if err != nil || value.Eligible != allowed || !value.RouteCompatible {
			t.Fatal(value, err)
		}
	}
	check(false)
	expires := time.Now().UTC().Add(time.Hour)
	in := mailprocessing.GmailEligibilityInput{ProfileID: state.Draft.ID, PolicyVersion: 1, Enabled: true, OrganizationID: "synthetic-org", PrimaryEvidence: "review-1", SecondaryEvidence: "review-2", PrimaryConfirmed: true, ExpiresAt: &expires}
	if _, err = repo.SaveGmailEligibility(ctx, admin, in); !errors.Is(err, mailprocessing.ErrInvalid) {
		t.Fatal("missing secondary confirmation accepted", err)
	}
	in.SecondaryConfirmed = true
	confirmation, err := repo.SaveGmailEligibility(ctx, admin, in)
	if err != nil || !confirmation.Eligible || confirmation.Version != 1 {
		t.Fatal(confirmation, err)
	}
	check(true)
	if _, err = repo.SaveGmailEligibility(ctx, admin, in); !errors.Is(err, mailprocessing.ErrConflict) {
		t.Fatal("stale overwrite accepted", err)
	}
	policy.ExpectedVersion = 1
	if _, err = repo.SavePolicy(ctx, admin, policy); err != nil {
		t.Fatal(err)
	}
	check(false)
	in.PolicyVersion, in.ExpectedVersion = 2, 1
	if _, err = repo.SaveGmailEligibility(ctx, admin, in); err != nil {
		t.Fatal(err)
	}
	check(true)
	verifyGmailProcessingBindingAndReaderFailures(t, repo, runtime, admin)
	registerTypeSafeFixture(t, runtime, admin, 1)
	check(false)
}

func verifyGmailProcessingBindingAndReaderFailures(t *testing.T, repo *MailProcessingRepository, runtime *AIRuntimeRepository, admin string) {
	t.Helper()
	ctx := context.Background()
	f := processingFixture{repo: repo, runtime: runtime, admin: admin, owner: uuid.NewString(), account: uuid.NewString(), folder: uuid.NewString()}
	path := filepath.Join(t.TempDir(), "gmail-keys.json")
	if err := secretstore.Initialize(path); err != nil {
		t.Fatal(err)
	}
	var err error
	f.keys, err = secretstore.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = runtime.pool.Exec(ctx, `WITH owner AS (
 INSERT INTO users(id,state) VALUES($1,'active') RETURNING id
), account AS (
 INSERT INTO mail_accounts(id,owner_id,provider,label,state,version,credential_version) SELECT $2,id,'gmail','Synthetic','ready',1,1 FROM owner RETURNING id,owner_id
), credential AS (
 INSERT INTO mail_account_credentials(id,account_id,owner_id,version,key_id,ciphertext,state) SELECT gen_random_uuid(),id,owner_id,1,'synthetic','synthetic','active' FROM account
) INSERT INTO mail_account_folders(id,account_id,name,delimiter,selectable,available,selected) SELECT $3,id,'INBOX','/',true,true,true FROM account`, f.owner, f.account, f.folder); err != nil {
		t.Fatal(err)
	}
	preview, err := repo.Preview(ctx, f.owner, f.account)
	if err != nil || preview.Ready || preview.BlockedReason != "reauthorization_required" {
		t.Fatal("legacy Google token was not blocked by the MCP binding", preview.BlockedReason, err)
	}
	bindSyntheticGmailMCP(t, f)
	for _, code := range []string{"authentication_failed", "reauthorization_required"} {
		message := f.add(t, 1)[0]
		if _, err = runtime.pool.Exec(ctx, `INSERT INTO mail_message_folder_memberships(owner_id,account_id,message_id,folder_id) VALUES($1,$2,$3,$4)`, f.owner, f.account, message, f.folder); err != nil {
			t.Fatal(err)
		}
		preview, err := repo.Preview(ctx, f.owner, f.account)
		if err != nil || !preview.Ready || preview.ProfileID == nil {
			t.Fatal("bound Gmail account unexpectedly blocked", preview.BlockedReason, err)
		}
		f.in = mailprocessing.Input{ExpectedVersion: preview.ExpectedVersion, RuntimeVersion: preview.RuntimeVersion, ProfileID: *preview.ProfileID, PolicyVersion: preview.PolicyVersion, RequestID: uuid.NewString(), MaxMessages: 1, Confirmed: true}
		if _, err = repo.Request(ctx, f.owner, f.account, f.in); err != nil {
			t.Fatal(err)
		}
		lease, _ := f.start(t)
		if err = repo.Finish(ctx, lease, mailprocessing.Completion{State: "failed", ErrorCode: code}); err != nil {
			t.Fatal(err)
		}
		var state string
		if err = runtime.pool.QueryRow(ctx, `SELECT state FROM mail_accounts WHERE id=$1`, f.account).Scan(&state); err != nil || state != "needs_reauth" {
			t.Fatal("access loss did not invalidate the Gmail account", code, state, err)
		}
		if _, err = runtime.pool.Exec(ctx, `UPDATE mail_accounts SET state='ready' WHERE id=$1`, f.account); err != nil {
			t.Fatal(err)
		}
	}
}
