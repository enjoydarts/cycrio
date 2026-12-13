-- +goose Up
ALTER TABLE provider_credentials DROP CONSTRAINT provider_credentials_provider_check;
ALTER TABLE provider_credentials ADD CONSTRAINT provider_credentials_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic','resend','clerk_webhook','resend_webhook','gmail_oauth','gmail_mcp_oauth','outlook_oauth','clerk_backend','healthchecks','posthog','onesignal','logo_dev'));
INSERT INTO provider_credentials(provider) VALUES ('logo_dev');

CREATE TABLE external_service_logos (
    domain_hash bytea PRIMARY KEY CHECK (octet_length(domain_hash)=32),
    image bytea NOT NULL CHECK (octet_length(image) BETWEEN 1 AND 262144),
    content_type text NOT NULL CHECK (content_type IN ('image/webp','image/png')),
    expires_at timestamptz NOT NULL
);
CREATE INDEX external_service_logos_expiry ON external_service_logos(expires_at);

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT FROM provider_credentials WHERE provider='logo_dev' AND version>0) THEN
  RAISE EXCEPTION 'Logo.dev credential history must be retained';
 END IF;
END $$;
-- +goose StatementEnd
DROP TABLE external_service_logos;
DELETE FROM provider_credentials WHERE provider='logo_dev';
ALTER TABLE provider_credentials DROP CONSTRAINT provider_credentials_provider_check;
ALTER TABLE provider_credentials ADD CONSTRAINT provider_credentials_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic','resend','clerk_webhook','resend_webhook','gmail_oauth','gmail_mcp_oauth','outlook_oauth','clerk_backend','healthchecks','posthog','onesignal'));
