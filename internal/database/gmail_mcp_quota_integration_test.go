//go:build integration

package database

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/google/uuid"
)

func TestGmailMCPQuotaSerializesCompetingWorkers(t *testing.T) {
	ctx := t.Context()
	runtime, owner, _ := runtimeFixture(t)
	const workers = 6
	var wg sync.WaitGroup
	outcomes := make(chan error, workers)
	for range workers {
		wg.Go(func() {
			tx, err := runtime.pool.Begin(ctx)
			if err != nil {
				outcomes <- err
				return
			}
			defer tx.Rollback(ctx)
			if err = reserveGmailMCPUsage(ctx, tx, owner, "synthetic-quota", 20, 10, 700); err == nil {
				err = tx.Commit(ctx)
			}
			outcomes <- err
		})
	}
	wg.Wait()
	close(outcomes)
	accepted := 0
	for err := range outcomes {
		if err == nil {
			accepted++
			continue
		}
		var adapter mailaccounts.AdapterError
		_, reset, dayErr := gmailMCPQuotaDay(time.Now())
		if !errors.As(err, &adapter) || adapter.Code != "gmail_mcp_quota_exceeded" || dayErr != nil || !adapter.RetryAt.Equal(reset) {
			t.Fatal(err)
		}
	}
	var used int
	if err := runtime.pool.QueryRow(ctx, `SELECT daily_units FROM gmail_mcp_project_usage WHERE project_id='synthetic-quota'`).Scan(&used); err != nil || accepted != 2 || used != 20 {
		t.Fatal(accepted, used, err)
	}
}

func TestGmailMCPQuotaRequiresTheCurrentBindingAndRespectsRetryTime(t *testing.T) {
	ctx := t.Context()
	f := processingForAPIProvider(t, "gmail")
	r := NewMailOAuthRepository(f.runtime.pool, f.keys)
	clientID, err := r.ActiveClient(ctx, "gmail")
	if err != nil {
		t.Fatal(err)
	}
	credential := mailaccounts.CredentialVersion{OwnerID: f.owner, AccountID: f.account}
	if err = f.runtime.pool.QueryRow(ctx, `SELECT id,version FROM mail_account_credentials WHERE account_id=$1 AND state='active'`, f.account).Scan(&credential.ID, &credential.Version); err != nil {
		t.Fatal(err)
	}
	const project = "synthetic-quota"
	assertCode := func(err error, code string) mailaccounts.AdapterError {
		t.Helper()
		var problem mailaccounts.AdapterError
		if !errors.As(err, &problem) || problem.Code != code {
			t.Fatalf("wanted %s, got %v", code, err)
		}
		return problem
	}
	assertCode(r.ReserveGmailMCPQuota(ctx, credential, uuid.NewString(), project, 0, 1, 1), "reauthorization_required")
	if err = r.ReserveGmailMCPQuota(ctx, credential, clientID, project, 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	if err = r.ObserveGmailMCPQuota(ctx, project, 45*time.Second, false); err != nil {
		t.Fatal(err)
	}
	problem := assertCode(r.ReserveGmailMCPQuota(ctx, credential, clientID, project, 0, 1, 1), "gmail_mcp_quota_exceeded")
	if problem.RetryAt.Before(before.Add(44*time.Second)) || problem.RetryAt.After(time.Now().Add(46*time.Second)) {
		t.Fatal("short rate limit was converted to a daily stop", problem.RetryAt)
	}
}
