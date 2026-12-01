//go:build integration

package database

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/ai"
	"github.com/enjoydarts/cycrio/internal/airuntime"
	"github.com/enjoydarts/cycrio/internal/credentials"
	"github.com/enjoydarts/cycrio/internal/mailprocessing"
	"github.com/enjoydarts/cycrio/internal/modelcatalog"
	"github.com/enjoydarts/cycrio/internal/secretstore"
	"github.com/google/uuid"
)

func typeSafeProcessingFixture(t *testing.T) (processingFixture, string) {
	t.Helper()
	f := processingSetup(t)
	ctx := context.Background()
	catalog := NewModelCatalogRepository(f.runtime.pool)
	settings, err := catalog.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	models, err := catalog.List(ctx, modelcatalog.Filter{Provider: modelcatalog.TypeSafeProvider, Limit: 1})
	if err != nil || len(models.Models) != 1 {
		t.Fatal("missing fixed model", err)
	}
	settings, err = catalog.SaveSettings(ctx, f.admin, modelcatalog.SettingsInput{ExpectedVersion: settings.Version, PrimaryModelID: models.Models[0].ID, SecondaryModelID: *settings.SecondaryModelID})
	if err != nil {
		t.Fatal(err)
	}
	key := uuid.NewString()
	if _, err := NewCredentialRepository(f.runtime.pool).Put(ctx, f.admin, 0, credentials.CredentialVersion{ID: key, Provider: modelcatalog.TypeSafeProvider, Version: 1, Envelope: secretstore.Envelope{KeyID: "synthetic", Ciphertext: []byte("synthetic")}}); err != nil {
		t.Fatal(err)
	}
	s, err := f.runtime.SaveProfile(ctx, f.admin, airuntime.ConfigInput{ExpectedVersion: f.in.RuntimeVersion, CatalogSettingsID: *settings.ID, MaxInputBytes: 4096, MaxOutputTokens: 512, TimeoutSeconds: 30})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.runtime.pool.Exec(ctx, `UPDATE ai_runtime_settings SET active_id=$1 WHERE singleton`, s.Draft.ID); err != nil {
		t.Fatal(err)
	}
	policy, err := f.repo.SavePolicy(ctx, f.admin, mailprocessing.PolicyInput{ProfileID: s.Draft.ID, Enabled: true, PrimaryRetention: "Synthetic retention", SecondaryRetention: "Synthetic retention", PrimaryConfirmed: true, SecondaryConfirmed: true})
	if err != nil {
		t.Fatal(err)
	}
	f.in.RuntimeVersion, f.in.ProfileID, f.in.PolicyVersion = s.Version, s.Draft.ID, policy.Policy.Version
	return f, key
}

func setSyntheticTypeSafeHold(t *testing.T, f processingFixture, id string) {
	t.Helper()
	if _, err := f.runtime.pool.Exec(context.Background(), `INSERT INTO typesafe_provider_holds(credential_id,reason,retry_at) VALUES($1,'typesafe_rate_limited',clock_timestamp()+interval '1 hour')`, id); err != nil {
		t.Fatal(err)
	}
}

func TestTypeSafeHoldKeepsClaimedUnsentMessagesSelectable(t *testing.T) {
	for _, transition := range []string{"claim", "start", "batch"} {
		t.Run(transition, func(t *testing.T) {
			ctx := context.Background()
			f, key := typeSafeProcessingFixture(t)
			f.add(t, 2)
			run, err := f.repo.Request(ctx, f.owner, f.account, f.in)
			if err != nil {
				t.Fatal(err)
			}
			if transition == "claim" {
				setSyntheticTypeSafeHold(t, f, key)
				if leases, err := f.repo.Claim(ctx); err != nil || len(leases) != 0 {
					t.Fatal("held run was leased", err)
				}
			} else {
				leases, err := f.repo.Claim(ctx)
				if err != nil || len(leases) != 1 {
					t.Fatal("queued run did not lease", err)
				}
				setSyntheticTypeSafeHold(t, f, key)
				if transition == "batch" {
					_, err = f.repo.StartBatch(ctx, leases[0], 2)
				} else {
					_, err = f.repo.Start(ctx, leases[0])
				}
				if !errors.Is(err, mailprocessing.ErrNotFound) {
					t.Fatal("held work reached a reader", err)
				}
			}
			var cancelled, calls int
			if err := f.runtime.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM mail_processing_items WHERE run_id=$1 AND state='cancelled' AND error_code='typesafe_rate_limited'),(SELECT count(*) FROM ai_calls c JOIN mail_processing_items i ON i.id=c.operation_id WHERE i.run_id=$1)`, run.ID).Scan(&cancelled, &calls); err != nil || cancelled != 2 || calls != 0 {
				t.Fatal("unsent work was consumed or produced a call marker", cancelled, calls, err)
			}
			preview, err := f.repo.Preview(ctx, f.owner, f.account)
			if err != nil || preview.PendingCount != 2 || preview.BlockedReason != "typesafe_rate_limited" {
				t.Fatal("hold or pending availability was lost", preview.BlockedReason, preview.PendingCount, err)
			}
			if _, err := f.runtime.pool.Exec(ctx, `UPDATE typesafe_provider_holds SET retry_at=clock_timestamp()-interval '1 second' WHERE credential_id=$1`, key); err != nil {
				t.Fatal(err)
			}
			f.in.RequestID = uuid.NewString()
			resumed, err := f.repo.Request(ctx, f.owner, f.account, f.in)
			if err != nil || resumed.TotalCount != 2 {
				t.Fatal("expired hold did not restore the exact pending work", err)
			}
		})
	}
}

func TestTypeSafeHoldCancelsOnlyUnsubmittedBatchChild(t *testing.T) {
	ctx := context.Background()
	f, key := typeSafeProcessingFixture(t)
	lease, works := processingBatch(t, f, 2)
	classified, unsent := batchLease(lease, works[0]), batchLease(lease, works[1])
	primary, err := f.repo.BeginCall(ctx, classified, "classification")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.FinishCall(ctx, primary.ID, airuntime.CallUpdate{Outcome: "success", HTTPStatus: 200, Cost: ai.Cost{Status: "unknown"}}); err != nil {
		t.Fatal(err)
	}
	setSyntheticTypeSafeHold(t, f, key)
	if _, err := f.repo.BeginCall(ctx, unsent, "classification"); !errors.Is(err, mailprocessing.ErrNotFound) {
		t.Fatal("held child was not cancelled before its call marker", err)
	}
	if _, err := f.repo.BeginCall(ctx, classified, "classification"); !errors.Is(err, mailprocessing.ErrConflict) {
		t.Fatal("already-started classification was treated as unsent", err)
	}
	if _, err := f.repo.BeginCall(ctx, classified, "extraction"); err != nil {
		t.Fatal("unrelated primary hold blocked independently eligible extraction", err)
	}
	var status, code string
	var calls int
	if err := f.runtime.pool.QueryRow(ctx, `SELECT state,error_code,(SELECT count(*) FROM ai_calls WHERE operation_id=i.id) FROM mail_processing_items i WHERE id=$1`, unsent.AttemptID).Scan(&status, &code, &calls); err != nil || status != "cancelled" || code != "typesafe_rate_limited" || calls != 0 {
		t.Fatal("unsent child lost pending eligibility", status, code, calls, err)
	}
}

func TestTypeSafeHoldAutomaticProcessingResumesUnsentAfter429(t *testing.T) {
	ctx := context.Background()
	f, key := typeSafeProcessingFixture(t)
	f, automation, input := automaticFixtureForProcessing(t, f)
	initial := automaticBootstrap(t, f, automation, input, 2)
	automaticDiscover(t, f, automation, syncRefs(2), 2)
	leases, err := f.repo.Claim(ctx)
	if err != nil || len(leases) != 1 {
		t.Fatal("expected automatic processing lease", err)
	}
	works, err := f.repo.StartBatch(ctx, leases[0], 2)
	if err != nil || len(works) != 2 {
		t.Fatal("expected automatic batch of two", err)
	}
	sent, unsent := batchLease(leases[0], works[0]), batchLease(leases[0], works[1])
	started, err := f.repo.BeginCall(ctx, sent, "classification")
	if err != nil {
		t.Fatal(err)
	}
	setSyntheticTypeSafeHold(t, f, key)
	if _, err = automation.Tick(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if _, err = f.repo.BeginCall(ctx, unsent, "classification"); !errors.Is(err, mailprocessing.ErrNotFound) {
		t.Fatal("held automatic sibling could begin", err)
	}
	if _, err = f.repo.FinishCall(ctx, started.ID, airuntime.CallUpdate{Outcome: "typesafe_rate_limited", HTTPStatus: 429, RetryAfter: time.Minute, Cost: ai.Cost{Status: "unknown"}}); err != nil {
		t.Fatal("in-flight classification could not finish recording", err)
	}
	if err = f.repo.Finish(ctx, sent, mailprocessing.Completion{State: "failed", ErrorCode: "typesafe_rate_limited"}); err != nil {
		t.Fatal(err)
	}
	if _, err = automation.Tick(ctx, 10); err != nil {
		t.Fatal(err)
	}
	blocked, err := automation.Read(ctx, f.owner, f.account)
	if err != nil || blocked.Ready || blocked.Reason != "typesafe_rate_limited" || blocked.Generation != initial.Generation {
		t.Fatal("429 did not retain and temporarily block owner consent", blocked.Reason, err)
	}
	if _, err = f.runtime.pool.Exec(ctx, `UPDATE typesafe_provider_holds SET retry_at=clock_timestamp()-interval '1 second' WHERE credential_id=$1`, key); err != nil {
		t.Fatal(err)
	}
	if _, err = automation.Tick(ctx, 10); err != nil {
		t.Fatal(err)
	}
	var message string
	if err = f.runtime.pool.QueryRow(ctx, `SELECT message_id FROM mail_processing_items WHERE state='queued' AND account_id=$1`, f.account).Scan(&message); err != nil || message != works[1].MessageID {
		t.Fatal("automatic resumption did not select the unsent message", err)
	}
	var sentState string
	var sentAttempts int
	if err = f.runtime.pool.QueryRow(ctx, `SELECT state,(SELECT count(*) FROM mail_processing_items WHERE message_id=i.message_id) FROM mail_processing_items i WHERE i.id=$1`, sent.AttemptID).Scan(&sentState, &sentAttempts); err != nil || sentState != "failed" || sentAttempts != 1 {
		t.Fatal("already submitted message was changed or automatically retried", sentState, sentAttempts, err)
	}
}
