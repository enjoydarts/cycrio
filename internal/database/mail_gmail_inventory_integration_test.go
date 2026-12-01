//go:build integration

package database

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/enjoydarts/cycrio/internal/airuntime"
	"github.com/enjoydarts/cycrio/internal/mailprocessing"
	"github.com/enjoydarts/cycrio/internal/subscriptions"
	"github.com/google/uuid"
)

func TestGmailRetentionInventoryCountsOnlyProvenOwnerRecords(t *testing.T) {
	f := processingSetup(t)
	ctx := context.Background()
	contract, result := financialContract(t, f, financialEvent("payment", "123", "2026-11-01"), financialEvent("refund", "23", "2026-11-02"))
	pool := f.runtime.pool
	foreignAccount := f
	foreignAccount.account, foreignAccount.folder = uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `WITH a AS (
	 INSERT INTO mail_accounts(id,owner_id,label,state,version,credential_version) VALUES($1,$2,'Synthetic','ready',1,1) RETURNING id,owner_id
	), c AS (
	 INSERT INTO mail_account_credentials(id,account_id,owner_id,version,key_id,ciphertext,state) SELECT gen_random_uuid(),id,owner_id,1,'synthetic','synthetic','active' FROM a
	) INSERT INTO mail_account_folders(id,account_id,name,delimiter,selectable,available,selected) SELECT $3,id,'INBOX','/',true,true,true FROM a`, foreignAccount.account, f.owner, foreignAccount.folder); err != nil {
		t.Fatal(err)
	}
	otherResult := subscriptionResult(t, foreignAccount, 1)
	if _, err := NewSubscriptionRepository(pool).AttachSource(ctx, f.owner, contract, subscriptions.SourceInput{ExpectedVersion: 2, SourceResultID: otherResult, Confirmed: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO notification_events(id,owner_id,kind,source_key,facts,account_id,scheduled_at)
	 VALUES(gen_random_uuid(),$1,'import_error','inventory-fixture-1','{}',$2,now()),(gen_random_uuid(),$1,'import_error','inventory-fixture-2','{}',$3,now()),(gen_random_uuid(),$1,'renewal','inventory-fixture-3','{}',NULL,now())`, f.owner, f.account, foreignAccount.account); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{result, otherResult, uuid.NewString()} {
		if _, err := f.runtime.BeginCall(ctx, airuntime.BeginCallInput{OperationID: id, ProfileID: f.in.ProfileID, Scope: "user", ConsumingUserID: &f.owner, Stage: "classification", AttemptNo: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for _, unexpectedOwner := range []string{f.other, f.admin} {
		if _, err := f.repo.GmailRetentionInventory(ctx, unexpectedOwner, f.account); !errors.Is(err, mailprocessing.ErrNotFound) {
			t.Fatal("foreign inventory became available", err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE mail_accounts SET provider='gmail',state='disconnected',removed_at=now() WHERE id=$1`, f.account); err != nil {
		t.Fatal(err)
	}
	for _, unexpectedOwner := range []string{f.other, f.admin} {
		if _, err := f.repo.GmailRetentionInventory(ctx, unexpectedOwner, f.account); !errors.Is(err, mailprocessing.ErrNotFound) {
			t.Fatal("other owner or administrator could view Gmail inventory", err)
		}
	}
	if _, err := f.repo.GmailRetentionInventory(ctx, f.owner, foreignAccount.account); !errors.Is(err, mailprocessing.ErrNotFound) {
		t.Fatal("inventory applied to a different provider", err)
	}
	viaService := mailprocessing.NewService(f.repo, nil, nil, nil, nil)
	inventory, err := viaService.GmailRetentionInventory(ctx, f.owner, f.account)
	if err != nil || inventory.MixedSourceContracts != 1 {
		t.Fatal("owner could not inspect Gmail mixed provenance", err)
	}
	for key, count := range map[string]int64{"discovered_messages": 1, "processing_runs": 1, "processing_results": 1, "contracts": 1, "contract_sources": 2, "ai_calls": 1, "notifications": 1} {
		if inventory.Records[key] != count {
			t.Errorf("unexpected count for %s: got %d, want %d", key, inventory.Records[key], count)
		}
	}
	for _, limitation := range []string{"contract_field_provenance", "source_free_ai_calls", "source_free_notifications"} {
		if !slices.Contains(inventory.Unresolved, limitation) {
			t.Errorf("missing provenance limitation %s", limitation)
		}
	}
}

func TestGmailRetentionInventoryCountsCancelledScheduleWithRetainedEvidence(t *testing.T) {
	f, repo, contract, schedule, _ := scheduledFixture(t)
	ctx := context.Background()
	if _, err := repo.CancelScheduledChange(ctx, f.owner, contract.ID, schedule.ID, subscriptions.CancelScheduledChangeInput{ExpectedVersion: 1, Confirmed: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.runtime.pool.Exec(ctx, `UPDATE mail_accounts SET provider='gmail' WHERE id=$1`, f.account); err != nil {
		t.Fatal(err)
	}
	inventory, err := f.repo.GmailRetentionInventory(ctx, f.owner, f.account)
	if err != nil || inventory.Records["contracts"] != 1 || inventory.Records["scheduled_changes"] != 1 || inventory.Records["scheduled_sources"] != 0 || inventory.Records["contract_sources"] != 0 {
		t.Fatal("retained cancelled schedule should count without its released reservation", err)
	}
}
