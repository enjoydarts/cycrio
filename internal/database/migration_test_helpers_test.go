//go:build integration

package database

import (
	"testing"

	"github.com/pressly/goose/v3"
)

const latestMigrationVersion = 60

// Budget tables first exist in v35 and are not legacy records in snapshots
// compared against earlier schemas. Exclude only these explicit new tables;
// empty legacy tables must remain covered by the record comparisons.
func preBudgetMigrationTable(table string) bool {
	switch table {
	case "api_tokens", "gmail_ai_eligibility", "gmail_ai_eligibility_audit", "gmail_mcp_account_bindings", "gmail_mcp_project_usage", "gmail_mcp_owner_usage", "typesafe_provider_holds", "external_service_logos", "user_logo_preferences":
		return false
	case "notification_review_pending", "notification_review_state", "notification_review_runs", "notification_review_seen", "notification_review_sources", "healthchecks_ping_schedule", "push_devices", "push_device_challenges", "push_device_requests", "notification_push_targets":
		return false
	case "subscription_scheduled_changes", "subscription_scheduled_change_sources", "research_call_traces", "research_call_costs", "price_research_items", "ai_user_budgets", "ai_user_budget_audit", "user_erasure_requests", "erased_identities", "erased_resend_email_receipts", "anonymous_ai_costs", "erased_ai_call_receipts", "anonymous_ai_cost_revisions", "anonymous_audit_counts", "clerk_erasure_outbox":
		return false
	default:
		return true
	}
}

// assertMigrationRange checks every applied version, including direction and
// count, so adding newer migrations does not weaken an older round-trip test.
func assertMigrationRange(t *testing.T, results []*goose.MigrationResult, err error, first, last int64) {
	t.Helper()
	if err != nil {
		t.Fatal(results, err)
	}
	step := int64(1)
	count := last - first + 1
	if last < first {
		step = -1
		count = first - last + 1
	}
	if int64(len(results)) != count {
		t.Fatalf("migration range %d..%d: got %d results: %v", first, last, len(results), results)
	}
	direction := "up"
	if step < 0 {
		direction = "down"
	}
	for i, result := range results {
		want := first + int64(i)*step
		if result == nil || result.Source == nil || result.Source.Version != want || result.Direction != direction || result.Error != nil {
			t.Fatalf("migration range %d..%d: index %d must be %s version %d: %v", first, last, i, direction, want, result)
		}
	}
}

// These columns only exist from v19/v20 onward. Compare the complete legacy
// record while allowing those independent migrations to be removed/reapplied.
func mailConnectionMigrationColumns(table string) []string {
	switch table {
	case "subscriptions":
		return []string{"display_name", "next_billing_mode", "deleted_at", "deleted_expected_version", "contract_kind", "effective_date", "access_end_date", "trial_end_date", "auto_renew", "logo_domain"}
	case "subscription_sources":
		return []string{"affects_billing_anchor"}
	case "mail_accounts":
		return []string{"host", "port", "removed_at"}
	case "mail_account_folders":
		return []string{"display_name"}
	case "mail_sync_run_folders", "mail_sync_cursors", "mail_automation_progress":
		return []string{"cursor_key_id", "cursor_ciphertext"}
	case "mail_sync_runs":
		return []string{"gmail_search_partial"}
	case "mail_discovered_messages":
		return []string{"remote_fingerprint"}
	case "mail_processing_items":
		return []string{"received_at"}
	case "ai_calls":
		return []string{"mail_account_id"}
	default:
		return []string{}
	}
}

// These provider registrations and the initial Jev price postdate the
// cross-migration snapshots. Keep checking every legacy row in those tables.
const legacyProviderSeedFilter = `COALESCE(to_jsonb(t)->>'provider','') NOT IN ('clerk_webhook','resend_webhook','gmail_oauth','outlook_oauth','clerk_backend','healthchecks','posthog','onesignal','typesafe','gmail_mcp_oauth','logo_dev')
 AND COALESCE(to_jsonb(t)->>'id','')<>'bc5d36f1-cc42-4d7d-9c84-a156115be272'`
