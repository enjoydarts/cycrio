//go:build integration

package database

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/billing"
	"github.com/enjoydarts/cycrio/internal/credentials"
	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/enjoydarts/cycrio/internal/mailoauth"
	"github.com/enjoydarts/cycrio/internal/notifications"
	"github.com/enjoydarts/cycrio/internal/subscriptions"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func bindSyntheticGmailMCP(t *testing.T, f processingFixture) string {
	t.Helper()
	ctx := context.Background()
	repo := NewMailOAuthRepository(f.runtime.pool, f.keys)
	client, err := repo.ActiveClient(ctx, "gmail")
	if errors.Is(err, mailaccounts.ErrNotFound) {
		encoded, _ := json.Marshal(syntheticGmailMCPConfig())
		if _, err = credentials.NewService(NewCredentialRepository(f.runtime.pool), f.keys).Put(ctx, f.admin, mailoauth.GmailMCPCredentialProvider, 0, string(encoded)); err != nil {
			t.Fatal(err)
		}
		client, err = repo.ActiveClient(ctx, "gmail")
	}
	if err != nil {
		t.Fatal(err)
	}
	tag, err := f.runtime.pool.Exec(ctx, `INSERT INTO gmail_mcp_account_bindings(owner_id,account_id,account_credential_version,oauth_client_id)
 SELECT owner_id,id,credential_version,$3 FROM mail_accounts WHERE owner_id=$1 AND id=$2 AND provider='gmail'`, f.owner, f.account, client)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal("synthetic Gmail account binding failed", err)
	}
	return client
}

func syntheticGmailMCPConfig() mailoauth.Config {
	return mailoauth.Config{ClientID: "synthetic-client", ClientSecret: "synthetic-secret", RedirectURI: "https://example.test/v1/mail/oauth/callback/gmail", ProjectID: "synthetic-gmail", Standard: true}
}

func setReuseMailState(t *testing.T, f processingFixture, provider, state string) {
	t.Helper()
	if _, err := f.runtime.pool.Exec(context.Background(), `UPDATE mail_accounts SET provider=$2,state=$3 WHERE id=$1`, f.account, provider, state); err != nil {
		t.Fatal(err)
	}
}

func TestGmailSourceReuseHidesAndRejectsPendingCandidates(t *testing.T) {
	f := processingSetup(t)
	ctx := context.Background()
	repo := NewSubscriptionRepository(f.runtime.pool)
	result := subscriptionResult(t, f, 1)
	for _, state := range []string{"disconnected", "needs_reauth", "unverified"} {
		t.Run(state, func(t *testing.T) {
			setReuseMailState(t, f, "gmail", state)
			page, err := repo.Candidates(ctx, f.owner, subscriptions.AnalysisFilter{Limit: 20})
			if err != nil || page.Total != 0 || len(page.Candidates) != 0 {
				t.Fatal("inactive Gmail candidate visible", page.Total, err)
			}
			if _, err := repo.Candidate(ctx, f.owner, result, 0); !errors.Is(err, subscriptions.ErrNotFound) {
				t.Fatal("inactive Gmail candidate resolved by ID", err)
			}
			pending, err := repo.AnalysisResults(ctx, f.owner, subscriptions.AnalysisFilter{State: "related", Review: "pending", Limit: 20})
			if err != nil || pending.Total != 0 || len(pending.Results) != 0 {
				t.Fatal("inactive Gmail result shown in pending review", pending.Total, err)
			}
			history, err := repo.AnalysisResults(ctx, f.owner, subscriptions.AnalysisFilter{Review: "all", Limit: 20})
			if err != nil || history.Total != 1 || len(history.Results) != 1 || history.Results[0].ID != result {
				t.Fatal("historical analysis lost", history.Total, err)
			}
			in := subscriptionInput()
			in.SourceResultID, in.SourceEventIndex = &result, autoPtr(0)
			if _, err := repo.Create(ctx, f.owner, in); !errors.Is(err, subscriptions.ErrConflict) {
				t.Fatal("inactive Gmail source approved", err)
			}
		})
	}
	setReuseMailState(t, f, "fastmail", "disconnected")
	if _, err := repo.Candidate(ctx, f.owner, result, 0); err != nil {
		t.Fatal("unrelated account candidate behavior changed", err)
	}
	if _, err := repo.Candidate(ctx, f.other, result, 0); !errors.Is(err, subscriptions.ErrNotFound) {
		t.Fatal("candidate exposed to another owner", err)
	}
}

func TestGmailSourceReuseRejectsReadyWithoutCurrentMCPBinding(t *testing.T) {
	f := processingSetup(t)
	ctx := context.Background()
	result := subscriptionResult(t, f, 1)
	setReuseMailState(t, f, "gmail", "ready")
	repo := NewSubscriptionRepository(f.runtime.pool)
	if _, err := repo.Candidate(ctx, f.owner, result, 0); !errors.Is(err, subscriptions.ErrNotFound) {
		t.Fatal("unbound ready Gmail candidate available", err)
	}
}

func TestGmailSourceReuseRejectsReadyAccountAfterOAuthCredentialChanges(t *testing.T) {
	for _, operation := range []string{"rotate", "disable"} {
		t.Run(operation, func(t *testing.T) {
			f := processingSetup(t)
			ctx := context.Background()
			result := subscriptionResult(t, f, 1)
			setReuseMailState(t, f, "gmail", "ready")
			bindSyntheticGmailMCP(t, f)
			repo := NewSubscriptionRepository(f.runtime.pool)
			if _, err := repo.Candidate(ctx, f.owner, result, 0); err != nil {
				t.Fatal("active binding did not permit candidate", err)
			}
			cs := credentials.NewService(NewCredentialRepository(f.runtime.pool), f.keys)
			var err error
			if operation == "rotate" {
				encoded, _ := json.Marshal(syntheticGmailMCPConfig())
				_, err = cs.Put(ctx, f.admin, mailoauth.GmailMCPCredentialProvider, 1, string(encoded))
			} else {
				_, err = cs.Disable(ctx, f.admin, mailoauth.GmailMCPCredentialProvider, 1)
			}
			if err != nil {
				t.Fatal(err)
			}
			var state string
			if err := f.runtime.pool.QueryRow(ctx, `SELECT state FROM mail_accounts WHERE id=$1`, f.account).Scan(&state); err != nil || state != "ready" {
				t.Fatal("registry update changed account generation", state, err)
			}
			if _, err := repo.Candidate(ctx, f.owner, result, 0); !errors.Is(err, subscriptions.ErrNotFound) {
				t.Fatal("obsolete OAuth credential kept candidate visible", err)
			}
			in := subscriptionInput()
			in.SourceResultID, in.SourceEventIndex = &result, autoPtr(0)
			if _, err := repo.Create(ctx, f.owner, in); !errors.Is(err, subscriptions.ErrConflict) {
				t.Fatal("obsolete OAuth credential allowed reusing candidate", err)
			}
		})
	}
}

func TestGmailMCPBindingLocksCredentialWithoutBlockingOwnerAudit(t *testing.T) {
	f := processingSetupOwned(t, true)
	ctx := context.Background()
	setReuseMailState(t, f, "gmail", "ready")
	client := bindSyntheticGmailMCP(t, f)
	ownerTx, err := NewMailAccountRepository(f.runtime.pool).beginOwned(ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	defer ownerTx.Rollback(ctx)
	if current, err := gmailMCPAccountCurrent(ctx, ownerTx, f.owner, f.account, true); err != nil || !current {
		t.Fatal("current binding did not acquire lock", current, err)
	}
	var yes bool
	if err := f.runtime.pool.QueryRow(ctx, `SELECT true FROM users WHERE id=$1 FOR KEY SHARE NOWAIT`, f.owner).Scan(&yes); err != nil || !yes {
		t.Fatal("owner serialization blocked credential audit FK validation", err)
	}
	for _, query := range []struct{ sql, id string }{
		{`SELECT true FROM provider_credentials WHERE provider=$1 FOR UPDATE NOWAIT`, mailoauth.GmailMCPCredentialProvider},
		{`SELECT true FROM credential_versions WHERE id=$1 FOR UPDATE NOWAIT`, client},
	} {
		err := f.runtime.pool.QueryRow(ctx, query.sql, query.id).Scan(&yes)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
			t.Fatal("credential update could cross protected check", err)
		}
	}
}

func TestGmailSourceReuseHoldsReservedChangeAndKeepsPriorValues(t *testing.T) {
	f, repo, contract, schedule, day := scheduledFixture(t)
	ctx := context.Background()
	setReuseMailState(t, f, "gmail", "disconnected")
	if applied, err := repo.applyScheduledChangesDue(ctx, 20, day); err != nil || applied != 0 {
		t.Fatal("disconnected source changed contract", applied, err)
	}
	current, err := repo.Get(ctx, f.owner, contract.ID)
	if err != nil || current.Version != contract.Version || current.Amount == nil || *current.Amount != "10" {
		t.Fatal("prior contract changed while holding source", err)
	}
	var state, reason string
	var reserved bool
	err = f.runtime.pool.QueryRow(ctx, `SELECT s.state,s.reason,EXISTS(SELECT 1 FROM subscription_scheduled_change_sources ref WHERE ref.schedule_id=s.id) FROM subscription_scheduled_changes s WHERE s.id=$1`, schedule.ID).Scan(&state, &reason, &reserved)
	if err != nil || state != "needs_review" || reason != "source_changed" || !reserved {
		t.Fatal("reserved change was not held for review", state, reason, reserved, err)
	}
}

func TestGmailSourceReuseSuppressesNewNotificationForLinkedContract(t *testing.T) {
	f := processingSetup(t)
	ctx := context.Background()
	repo := NewSubscriptionRepository(f.runtime.pool)
	result := subscriptionResult(t, f, 1)
	in := subscriptionInput()
	in.NextBillingDate, in.SourceResultID, in.SourceEventIndex = autoPtr("2026-11-10"), &result, autoPtr(0)
	linked, err := repo.Create(ctx, f.owner, in)
	if err != nil {
		t.Fatal(err)
	}
	in = subscriptionInput()
	in.Service, in.NextBillingDate = "Manually entered contract", autoPtr("2026-11-10")
	manual, err := repo.Create(ctx, f.owner, in)
	if err != nil {
		t.Fatal(err)
	}
	setReuseMailState(t, f, "gmail", "needs_reauth")
	notices := NewNotificationRepository(f.runtime.pool, "", func() time.Time {
		return time.Date(2026, time.November, 3, 1, 0, 0, 0, time.UTC)
	})
	if _, err := notices.GenerateNotifications(ctx, f.owner); err != nil {
		t.Fatal(err)
	}
	page, err := notices.Notifications(ctx, f.owner, notifications.Filter{Read: "all", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	renewals := 0
	for _, n := range page.Notifications {
		if n.Facts.Kind == notifications.Renewal {
			if n.Facts.ContractID == nil || *n.Facts.ContractID != manual.ID {
				t.Fatal("linked Gmail reminder generated")
			}
			renewals++
		}
	}
	if renewals != 1 {
		t.Fatal("manual reminder lost", renewals)
	}
	if current, err := repo.Get(ctx, f.owner, linked.ID); err != nil || len(current.Sources) != 1 || current.Version != linked.Version {
		t.Fatal("historical confirmation was lost", err)
	}
}

func TestGmailSourceReuseHoldsAutoBillingForMixedEvidence(t *testing.T) {
	f := processingSetup(t)
	ctx := context.Background()
	repo := NewSubscriptionRepository(f.runtime.pool)
	contract, _ := financialContract(t, f, financialEvent("payment", "10", "2026-01-01"))
	other := f
	other.account, other.folder = uuid.NewString(), uuid.NewString()
	credential := mailaccounts.CredentialVersion{ID: uuid.NewString(), OwnerID: f.owner, AccountID: other.account, Version: 1}
	var err error
	credential.Envelope, err = f.keys.Seal([]byte(`{"login":"c3ludGhldGlj","password":"c2VjcmV0"}`), mailaccounts.CredentialAAD(credential))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewMailAccountRepository(f.runtime.pool).Save(ctx, f.owner, other.account, 0, "Other synthetic", credential); err != nil {
		t.Fatal(err)
	}
	setReuseMailState(t, other, "fastmail", "ready")
	if _, err := f.runtime.pool.Exec(ctx, `INSERT INTO mail_account_folders(id,account_id,name,delimiter,selectable,available,selected) VALUES($1,$2,'INBOX','/',true,true,true)`, other.folder, other.account); err != nil {
		t.Fatal(err)
	}
	result := automationResult(t, other, financialEvent("payment", "15", "2026-02-01"))
	if _, err := repo.AttachSource(ctx, f.owner, contract, subscriptions.SourceInput{ExpectedVersion: 1, SourceResultID: result, SourceEventIndex: 0, Confirmed: true}); err != nil {
		t.Fatal(err)
	}
	control, _ := financialContract(t, other, financialEvent("payment", "20", "2026-03-01"))
	setReuseMailState(t, f, "gmail", "disconnected")
	enableFinancial(t, f)
	if n, err := recorder(t, f).RecordDue(ctx, 20); err != nil || n != 1 {
		t.Fatal("automatic billing acted on blocked evidence or lost unrelated evidence", n, err)
	}
	page, err := NewBillingRepository(f.runtime.pool).List(ctx, f.owner, control, billing.Filter{Limit: 10})
	if err != nil || page.Total != 1 {
		t.Fatal("unrelated billing event was held", page.Total, err)
	}
}
