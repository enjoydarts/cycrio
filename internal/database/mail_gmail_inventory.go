package database

import (
	"context"

	"github.com/enjoydarts/cycrio/internal/mailprocessing"
)

var _ mailprocessing.GmailInventoryRepository = (*MailProcessingRepository)(nil)

func (r *MailProcessingRepository) GmailRetentionInventory(ctx context.Context, owner, account string) (mailprocessing.GmailRetentionInventory, error) {
	var inventory mailprocessing.GmailRetentionInventory
	if !mailprocessing.ValidID(owner) || !mailprocessing.ValidID(account) {
		return inventory, mailprocessing.ErrInvalid
	}
	if err := r.pool.QueryRow(ctx, gmailInventoryQuery, owner, account).Scan(&inventory.Records, &inventory.MixedSourceContracts); err != nil {
		return inventory, processingError(err)
	}
	inventory.Unresolved = []string{
		"contract_field_provenance",
		"detached_or_source_free_billing_values",
		"source_free_ai_calls",
		"source_free_notifications",
		"candidate_projections",
		"external_copies_and_operational_history",
	}
	return inventory, nil
}

// One read-only statement gives the counts a consistent snapshot and always
// starts from an active owner's Gmail account, including removed connections.
// The joins use source identifiers. Change receipts keep their source IDs in
// the request. Scheduled changes retain those IDs after releasing reservations.
const gmailInventoryQuery = `
WITH account AS (
 SELECT a.id,a.owner_id FROM mail_accounts a JOIN users u ON u.id=a.owner_id
 WHERE a.owner_id=$1 AND a.id=$2 AND a.provider='gmail' AND u.state='active'
), results AS (
 SELECT i.owner_id,i.id FROM mail_processing_items i JOIN account a ON a.owner_id=i.owner_id AND a.id=i.account_id
), contract_sources AS (
 SELECT s.owner_id,s.subscription_id FROM subscription_sources s JOIN results i ON i.owner_id=s.owner_id AND i.id=s.result_id
), change_documents AS (
 SELECT owner_id,subscription_id,request_doc,NULL::uuid AS schedule_id FROM subscription_change_requests WHERE owner_id=$1
 UNION ALL
 SELECT owner_id,subscription_id,request_doc,id AS schedule_id FROM subscription_scheduled_changes WHERE owner_id=$1
), retained_changes AS (
 SELECT c.owner_id,c.subscription_id,c.schedule_id FROM change_documents c
 WHERE EXISTS (
  SELECT FROM results i WHERE i.owner_id=c.owner_id AND (
   i.id=CASE WHEN pg_input_is_valid(c.request_doc->>'source_result_id','uuid') THEN (c.request_doc->>'source_result_id')::uuid END
   OR EXISTS (
    SELECT FROM jsonb_array_elements(CASE WHEN jsonb_typeof(c.request_doc->'additional_sources')='array' THEN c.request_doc->'additional_sources' ELSE '[]'::jsonb END) ref
    WHERE i.id=CASE WHEN pg_input_is_valid(ref->>'result_id','uuid') THEN (ref->>'result_id')::uuid END
   )
  )
 )
), scheduled_sources AS (
 SELECT s.owner_id,s.schedule_id FROM subscription_scheduled_change_sources s JOIN results i ON i.owner_id=s.owner_id AND i.id=s.result_id
), scheduled_changes AS (
 SELECT c.owner_id,c.id,c.subscription_id FROM subscription_scheduled_changes c
 JOIN scheduled_sources s ON s.owner_id=c.owner_id AND s.schedule_id=c.id
 UNION SELECT owner_id,schedule_id,subscription_id FROM retained_changes WHERE schedule_id IS NOT NULL
), billing_sources AS (
 SELECT b.owner_id,b.subscription_id,b.entry_id FROM billing_event_sources b JOIN results i ON i.owner_id=b.owner_id AND i.id=b.result_id
), billing_detachments AS (
 SELECT b.owner_id,b.subscription_id,b.entry_id FROM billing_source_detachments b JOIN results i ON i.owner_id=b.owner_id AND i.id=b.result_id
), billing_work AS (
 SELECT b.owner_id,b.subscription_id,b.entry_id FROM billing_automation_work b JOIN results i ON i.owner_id=b.owner_id AND i.id=b.result_id
), billing_entries AS (
 SELECT owner_id,subscription_id,entry_id FROM billing_sources
 UNION SELECT owner_id,subscription_id,entry_id FROM billing_detachments
 UNION SELECT owner_id,subscription_id,entry_id FROM billing_work WHERE entry_id IS NOT NULL
), contracts AS (
 SELECT owner_id,subscription_id FROM contract_sources
 UNION SELECT owner_id,subscription_id FROM retained_changes WHERE schedule_id IS NULL
 UNION SELECT owner_id,subscription_id FROM scheduled_changes
 UNION SELECT owner_id,subscription_id FROM billing_entries
), calls AS (
 SELECT c.id FROM ai_calls c JOIN account a ON a.owner_id=c.consuming_user_id AND a.id=c.mail_account_id
 WHERE c.scope='user'
), notices AS (
 SELECT n.owner_id,n.id FROM notification_events n JOIN account a ON a.owner_id=n.owner_id
 WHERE n.account_id=a.id OR EXISTS (SELECT FROM results i WHERE i.owner_id=n.owner_id AND i.id=n.result_id)
)
SELECT jsonb_build_object(
 'credential_versions', (SELECT count(*) FROM mail_account_credentials WHERE owner_id=a.owner_id AND account_id=a.id),
 'folders', (SELECT count(*) FROM mail_account_folders WHERE account_id=a.id),
 'probes', (SELECT count(*) FROM mail_account_probes WHERE owner_id=a.owner_id AND account_id=a.id),
 'account_audit', (SELECT count(*) FROM mail_account_audit WHERE account_id=a.id),
 'discovered_messages', (SELECT count(*) FROM mail_discovered_messages WHERE owner_id=a.owner_id AND account_id=a.id),
 'message_memberships', (SELECT count(*) FROM mail_message_folder_memberships WHERE owner_id=a.owner_id AND account_id=a.id),
 'sync_runs', (SELECT count(*) FROM mail_sync_runs WHERE owner_id=a.owner_id AND account_id=a.id),
 'sync_run_folders', (SELECT count(*) FROM mail_sync_run_folders WHERE owner_id=a.owner_id AND account_id=a.id),
 'sync_cursors', (SELECT count(*) FROM mail_sync_cursors WHERE owner_id=a.owner_id AND account_id=a.id),
 'sync_audit', (SELECT count(*) FROM mail_sync_audit WHERE owner_id=a.owner_id AND account_id=a.id),
 'automation_configs', (SELECT count(*) FROM mail_automations WHERE owner_id=a.owner_id AND account_id=a.id),
 'automation_progress', (SELECT count(*) FROM mail_automation_progress WHERE owner_id=a.owner_id AND account_id=a.id),
 'processing_runs', (SELECT count(*) FROM mail_processing_runs WHERE owner_id=a.owner_id AND account_id=a.id),
 'processing_results', (SELECT count(*) FROM results),
 'processing_retry_batches', (SELECT count(*) FROM mail_processing_retry_batches WHERE owner_id=a.owner_id AND account_id=a.id),
 'processing_audit', (SELECT count(*) FROM mail_processing_audit WHERE owner_id=a.owner_id AND account_id=a.id),
 'candidate_dismissals', (SELECT count(*) FROM subscription_candidate_dismissals s JOIN results i ON i.owner_id=s.owner_id AND i.id=s.result_id),
 'candidate_automation_results', (SELECT count(*) FROM subscription_automation_results s JOIN results i ON i.owner_id=s.owner_id AND i.id=s.result_id),
 'candidate_automation_events', (SELECT count(*) FROM subscription_automation_events s JOIN results i ON i.owner_id=s.owner_id AND i.id=s.result_id),
 'contracts', (SELECT count(*) FROM contracts),
 'contract_sources', (SELECT count(*) FROM contract_sources),
 'contract_change_receipts', (SELECT count(*) FROM retained_changes WHERE schedule_id IS NULL),
 'scheduled_changes', (SELECT count(*) FROM scheduled_changes),
 'scheduled_sources', (SELECT count(*) FROM scheduled_sources),
 'billing_events', (SELECT count(*) FROM billing_entries),
 'billing_event_sources', (SELECT count(*) FROM billing_sources),
 'billing_source_detachments', (SELECT count(*) FROM billing_detachments),
 'billing_automation_work', (SELECT count(*) FROM billing_work),
 'billing_automation_events', (SELECT count(*) FROM billing_automation_events s JOIN results i ON i.owner_id=s.owner_id AND i.id=s.result_id),
 'ai_calls', (SELECT count(*) FROM calls),
 'ai_usage_revisions', (SELECT count(*) FROM ai_usage_revisions v JOIN calls c ON c.id=v.call_id),
 'notifications', (SELECT count(*) FROM notices),
 'notification_deliveries', (SELECT count(*) FROM notification_deliveries d JOIN notices n ON n.owner_id=d.owner_id AND n.id=d.notification_id),
 'notification_import_episodes', (SELECT count(*) FROM notification_import_episodes WHERE owner_id=a.owner_id AND account_id=a.id),
 'notification_review_records',
  (SELECT count(*) FROM notification_review_runs WHERE owner_id=a.owner_id AND account_id=a.id) +
  (SELECT count(*) FROM notification_review_seen WHERE owner_id=a.owner_id AND account_id=a.id) +
  (SELECT count(*) FROM notification_review_sources WHERE owner_id=a.owner_id AND account_id=a.id) +
  (SELECT count(*) FROM notification_review_pending WHERE owner_id=a.owner_id AND account_id=a.id)
), (
 SELECT count(DISTINCT src.subscription_id) FROM contract_sources src
 WHERE EXISTS (
  SELECT FROM subscription_sources other_source
  JOIN mail_processing_items other_result ON other_result.owner_id=other_source.owner_id AND other_result.id=other_source.result_id
  WHERE other_source.owner_id=src.owner_id AND other_source.subscription_id=src.subscription_id AND other_result.account_id<>a.id
 )
)
FROM account a`
