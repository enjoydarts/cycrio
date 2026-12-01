-- +goose Up
CREATE TABLE gmail_ai_eligibility (
 profile_id uuid PRIMARY KEY REFERENCES ai_profiles(id),
 policy_version bigint NOT NULL CHECK(policy_version>=0),
 version bigint NOT NULL CHECK(version>0),
 primary_credential_id uuid NOT NULL REFERENCES credential_versions(id),
 primary_credential_version bigint NOT NULL CHECK(primary_credential_version>0),
 secondary_credential_id uuid NOT NULL REFERENCES credential_versions(id),
 secondary_credential_version bigint NOT NULL CHECK(secondary_credential_version>0),
 route_id uuid NOT NULL,
 enabled boolean NOT NULL,
 organization_id text NOT NULL CHECK(length(organization_id)<=128),
 primary_evidence text NOT NULL CHECK(length(primary_evidence)<=128),
 secondary_evidence text NOT NULL CHECK(length(secondary_evidence)<=128),
 terms_version text NOT NULL CHECK(length(terms_version)<=64),
 changed_by uuid REFERENCES users(id) ON DELETE SET NULL,
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 expires_at timestamptz,
 CHECK((enabled AND policy_version>0 AND organization_id<>'' AND primary_evidence<>'' AND secondary_evidence<>'' AND expires_at>changed_at)
    OR (NOT enabled AND organization_id='' AND primary_evidence='' AND secondary_evidence='' AND expires_at IS NULL))
);
CREATE TABLE gmail_ai_eligibility_audit (
 profile_id uuid NOT NULL REFERENCES ai_profiles(id),
 version bigint NOT NULL CHECK(version>0),
 enabled boolean NOT NULL,
 actor_id uuid REFERENCES users(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(profile_id,version)
);

CREATE TABLE typesafe_provider_holds (
 credential_id uuid PRIMARY KEY REFERENCES credential_versions(id),
 reason text NOT NULL CHECK(reason IN ('typesafe_insufficient_balance','typesafe_rate_limited')),
 retry_at timestamptz,
 CHECK((reason='typesafe_rate_limited')=(retry_at IS NOT NULL))
);

ALTER TABLE mail_processing_items DROP CONSTRAINT mail_processing_items_error_code_check;
ALTER TABLE mail_processing_items ADD CONSTRAINT mail_processing_items_error_code_check CHECK(error_code IN ('','authentication_failed','tls_failed','connection_failed','timeout','invalid_response','cancelled','credentials_unavailable','source_missing','uid_validity_changed','input_too_large','unsupported_content','configuration_unavailable','execution_panic','recording_failed','lease_expired','invalid_request','transport_error','request_cancelled','response_read','response_too_large','invalid_json','provider_http','provider_error','model_mismatch','invalid_output','refusal','incomplete','generation_mismatch','provider_unavailable','budget_exceeded','budget_unknown','budget_pending','gmail_ai_eligibility_required','reauthorization_required','gmail_mcp_quota_exceeded','gmail_mcp_resync_required','gmail_mcp_content_omitted','typesafe_auth','typesafe_context_limit','typesafe_insufficient_balance','typesafe_invalid_request','typesafe_rate_limited','typesafe_redirect','typesafe_timeout','typesafe_unavailable'));

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT FROM gmail_ai_eligibility) OR EXISTS(SELECT FROM typesafe_provider_holds) THEN
  RAISE EXCEPTION 'Gmail AI eligibility confirmations must be retained';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE mail_processing_items DROP CONSTRAINT mail_processing_items_error_code_check;
ALTER TABLE mail_processing_items ADD CONSTRAINT mail_processing_items_error_code_check CHECK(error_code IN ('','authentication_failed','tls_failed','connection_failed','timeout','invalid_response','cancelled','credentials_unavailable','source_missing','uid_validity_changed','input_too_large','unsupported_content','configuration_unavailable','execution_panic','recording_failed','lease_expired','invalid_request','transport_error','request_cancelled','response_read','response_too_large','invalid_json','provider_http','provider_error','model_mismatch','invalid_output','refusal','incomplete','generation_mismatch','provider_unavailable','budget_exceeded','budget_unknown','budget_pending'));
DROP TABLE typesafe_provider_holds;
DROP TABLE gmail_ai_eligibility_audit;
DROP TABLE gmail_ai_eligibility;
