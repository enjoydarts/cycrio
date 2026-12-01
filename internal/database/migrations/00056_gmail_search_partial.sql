-- +goose Up
ALTER TABLE mail_sync_runs ADD COLUMN gmail_search_partial boolean NOT NULL DEFAULT false;

-- Let affected owners retry their saved scope explicitly without repeating
-- consent. The runtime still checks account and mail processing permissions.
UPDATE mail_automations a
SET state='stopped', version=a.version+1, updated_at=clock_timestamp()
FROM mail_accounts m
WHERE m.id=a.account_id AND m.owner_id=a.owner_id AND m.provider='gmail'
  AND m.removed_at IS NULL AND a.state='needs_confirmation'
  AND a.reason='gmail_mcp_content_omitted';

-- +goose Down
ALTER TABLE mail_sync_runs DROP COLUMN gmail_search_partial;
