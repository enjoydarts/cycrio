-- +goose Up
ALTER TABLE provider_credentials DROP CONSTRAINT provider_credentials_provider_check;
ALTER TABLE provider_credentials ADD CONSTRAINT provider_credentials_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic','resend','clerk_webhook','resend_webhook','gmail_oauth','gmail_mcp_oauth','outlook_oauth','clerk_backend','healthchecks','posthog','onesignal'));
INSERT INTO provider_credentials(provider) VALUES ('gmail_mcp_oauth');

-- Old credentials contain no verified Google subject. Freeze the existing
-- runs with the ordinary account generation check and preserve their rows.
UPDATE mail_accounts SET state='needs_reauth',version=version+1,checked_at=NULL,
 last_error='reauthorization_required',updated_at=clock_timestamp()
 WHERE provider='gmail' AND state IN ('ready','unverified') AND removed_at IS NULL;

-- A verified Gmail grant binds an account credential generation to its exact
-- platform OAuth client. The deferred FKs allow creation in the save guard.
CREATE TABLE gmail_mcp_account_bindings (
 owner_id uuid NOT NULL,
 account_id uuid NOT NULL,
 account_credential_version bigint NOT NULL,
 oauth_client_id uuid NOT NULL REFERENCES credential_versions(id),
 PRIMARY KEY(owner_id,account_id),
 FOREIGN KEY(owner_id,account_id) REFERENCES mail_accounts(owner_id,id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
 FOREIGN KEY(account_id,account_credential_version) REFERENCES mail_account_credentials(account_id,version) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
);

CREATE TABLE gmail_mcp_project_usage (
 project_id text PRIMARY KEY CHECK(project_id ~ '^[a-z][a-z0-9-]{4,28}[a-z0-9]$'),
 pacific_day date NOT NULL,
 daily_units integer NOT NULL DEFAULT 0 CHECK(daily_units BETWEEN 0 AND 5000),
 minute_at timestamptz NOT NULL,
 minute_units integer NOT NULL DEFAULT 0 CHECK(minute_units BETWEEN 0 AND 1200000),
 retry_at timestamptz
);
CREATE TABLE gmail_mcp_owner_usage (
 project_id text NOT NULL REFERENCES gmail_mcp_project_usage(project_id) ON DELETE CASCADE,
 owner_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 minute_at timestamptz NOT NULL,
 minute_units integer NOT NULL DEFAULT 0 CHECK(minute_units BETWEEN 0 AND 15000),
 PRIMARY KEY(project_id,owner_id)
);

ALTER TABLE mail_sync_runs DROP CONSTRAINT mail_sync_runs_error_code_check;
ALTER TABLE mail_sync_runs ADD CONSTRAINT mail_sync_runs_error_code_check CHECK(error_code IN ('','authentication_failed','tls_failed','connection_failed','timeout','response_too_large','folder_limit','invalid_response','credentials_unavailable','cancelled','lease_expired','uid_validity_changed','reauthorization_required','gmail_mcp_quota_exceeded','gmail_mcp_resync_required','gmail_mcp_content_omitted'));
ALTER TABLE mail_account_probes DROP CONSTRAINT mail_account_probes_error_code_check;
ALTER TABLE mail_account_probes ADD CONSTRAINT mail_account_probes_error_code_check CHECK(error_code IN ('','authentication_failed','tls_failed','connection_failed','timeout','response_too_large','folder_limit','invalid_response','credentials_unavailable','cancelled','lease_expired','reauthorization_required','gmail_mcp_quota_exceeded'));

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT FROM credential_versions WHERE provider='gmail_mcp_oauth') OR EXISTS(SELECT FROM gmail_mcp_project_usage) OR EXISTS(SELECT FROM gmail_mcp_account_bindings)
    OR EXISTS(SELECT FROM mail_sync_runs WHERE error_code IN ('reauthorization_required','gmail_mcp_quota_exceeded','gmail_mcp_resync_required','gmail_mcp_content_omitted')) THEN
  RAISE EXCEPTION 'Gmail MCP configuration and use must be retained';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE mail_account_probes DROP CONSTRAINT mail_account_probes_error_code_check;
ALTER TABLE mail_account_probes ADD CONSTRAINT mail_account_probes_error_code_check CHECK(error_code IN ('','authentication_failed','tls_failed','connection_failed','timeout','response_too_large','folder_limit','invalid_response','credentials_unavailable','cancelled','lease_expired'));
ALTER TABLE mail_sync_runs DROP CONSTRAINT mail_sync_runs_error_code_check;
ALTER TABLE mail_sync_runs ADD CONSTRAINT mail_sync_runs_error_code_check CHECK(error_code IN ('','authentication_failed','tls_failed','connection_failed','timeout','response_too_large','folder_limit','invalid_response','credentials_unavailable','cancelled','lease_expired','uid_validity_changed'));
DROP TABLE gmail_mcp_owner_usage;
DROP TABLE gmail_mcp_project_usage;
DROP TABLE gmail_mcp_account_bindings;
DELETE FROM provider_credentials WHERE provider='gmail_mcp_oauth';
ALTER TABLE provider_credentials DROP CONSTRAINT provider_credentials_provider_check;
ALTER TABLE provider_credentials ADD CONSTRAINT provider_credentials_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic','resend','clerk_webhook','resend_webhook','gmail_oauth','outlook_oauth','clerk_backend','healthchecks','posthog','onesignal'));
