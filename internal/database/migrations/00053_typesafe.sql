-- +goose Up
ALTER TABLE provider_credentials DROP CONSTRAINT provider_credentials_provider_check;
ALTER TABLE provider_credentials ADD CONSTRAINT provider_credentials_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic','resend','clerk_webhook','resend_webhook','gmail_oauth','outlook_oauth','clerk_backend','healthchecks','posthog','onesignal'));
ALTER TABLE model_catalog DROP CONSTRAINT model_catalog_provider_check;
ALTER TABLE model_catalog ADD CONSTRAINT model_catalog_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic'));
ALTER TABLE catalog_sync DROP CONSTRAINT catalog_sync_provider_check;
ALTER TABLE catalog_sync ADD CONSTRAINT catalog_sync_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic'));
ALTER TABLE model_catalog_changes DROP CONSTRAINT model_catalog_changes_provider_check;
ALTER TABLE model_catalog_changes ADD CONSTRAINT model_catalog_changes_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic'));
ALTER TABLE ai_calls DROP CONSTRAINT ai_calls_provider_check;
ALTER TABLE ai_calls ADD CONSTRAINT ai_calls_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic') AND (provider<>'typesafe' OR stage='classification'));
ALTER TABLE anonymous_ai_costs DROP CONSTRAINT anonymous_ai_costs_provider_check;
ALTER TABLE anonymous_ai_costs ADD CONSTRAINT anonymous_ai_costs_provider_check CHECK(provider IN ('liquid','typesafe','openrouter','openai','anthropic') AND (provider<>'typesafe' OR stage='classification'));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION catalog_change_source(provider text,doc jsonb) RETURNS text LANGUAGE sql IMMUTABLE AS $$
 SELECT CASE WHEN doc->'current_price'->>'source_url' LIKE 'https://%' THEN doc->'current_price'->>'source_url'
  WHEN provider='openai' THEN 'https://developers.openai.com/api/docs/models'
  WHEN provider='anthropic' THEN 'https://platform.claude.com/docs/en/models/overview'
  WHEN provider='liquid' THEN 'https://www.liquid.ai/models'
  WHEN provider='typesafe' THEN 'https://docs.typesafe.ai/models'
  ELSE 'https://openrouter.ai/models' END;
$$;
-- +goose StatementEnd

INSERT INTO provider_credentials(provider) VALUES ('typesafe');
INSERT INTO catalog_sync(provider,automatic_enabled) VALUES ('typesafe',false);

-- +goose StatementBegin
DO $$
DECLARE
 model_id constant uuid := 'de2a634d-6c67-458b-94bc-a760be142c74';
 price_id constant uuid := 'bc5d36f1-cc42-4d7d-9c84-a156115be272';
 seed_captured_at constant timestamptz := '2026-12-01 00:00:00+00';
 model_doc jsonb;
 price_doc jsonb;
 price_hash text;
BEGIN
 price_doc := jsonb_build_object(
  'id',price_id,'model_id',model_id,'source','api','currency','USD',
  'rates','{"input":{"amount":"0.000000042","unit":"USD/token"},"output":{"amount":"0","unit":"USD/token"}}'::jsonb,
  'raw_pricing','{"input_per_million":"0.042","output_per_million":"0"}'::jsonb,
  'effective_from',NULL,'captured_at',seed_captured_at,'source_url','https://docs.typesafe.ai/models');
 -- Use the same canonical JSON representation as modelcatalog.PricingHash.
 price_hash := encode(sha256(convert_to('{"Currency":"USD","Rates":{"input":{"amount":"0.000000042","unit":"USD/token"},"output":{"amount":"0","unit":"USD/token"}},"Raw":{"input_per_million":"0.042","output_per_million":"0"},"Effective":null,"URL":"https://docs.typesafe.ai/models"}','UTF8')),'hex');
 model_doc := jsonb_build_object(
  'id',model_id,'provider','typesafe','model_id','jev-1.14.0','display_name','Jev 1.14',
  'source','api','available',true,'enabled',true,'version',1,'text_input',true,'structured_output',false,
  'context_length',64000,'raw_metadata',jsonb_build_object('name','jev-1.14.0','description','System One model','release_date','2026-10-14'),
  'api_price',price_doc,'current_price',price_doc,'created_at',seed_captured_at,'updated_at',seed_captured_at);
 INSERT INTO model_catalog(id,provider,model_id,source,base_doc,doc)
 VALUES (model_id,'typesafe','jev-1.14.0','api',model_doc,model_doc);
 INSERT INTO catalog_prices(id,model_id,source,currency,content_hash,doc,captured_at)
 VALUES (price_id,model_id,'api','USD',price_hash,price_doc,seed_captured_at);
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM provider_credentials WHERE provider='typesafe' AND version<>0)
 OR EXISTS (SELECT 1 FROM catalog_sync WHERE provider='typesafe' AND (version<>0 OR status<>'never' OR automatic_enabled OR next_sync_at IS NOT NULL))
 OR EXISTS (SELECT 1 FROM model_catalog WHERE provider='typesafe' AND (id<>'de2a634d-6c67-458b-94bc-a760be142c74' OR doc->>'version' IS DISTINCT FROM '1'))
 OR EXISTS (SELECT 1 FROM model_catalog_changes WHERE provider='typesafe' AND (model_id<>'de2a634d-6c67-458b-94bc-a760be142c74' OR kind<>'added'))
 OR EXISTS (SELECT 1 FROM catalog_prices WHERE model_id='de2a634d-6c67-458b-94bc-a760be142c74' AND id<>'bc5d36f1-cc42-4d7d-9c84-a156115be272') THEN
  RAISE EXCEPTION 'Cannot reverse TypeSafe catalog and credentials after use';
 END IF;
END;
$$;
-- +goose StatementEnd

ALTER TABLE model_catalog_changes DISABLE TRIGGER preserve_catalog_changes;
DELETE FROM model_catalog_changes WHERE provider='typesafe' AND model_id='de2a634d-6c67-458b-94bc-a760be142c74' AND kind='added';
ALTER TABLE model_catalog_changes ENABLE TRIGGER preserve_catalog_changes;
DELETE FROM catalog_prices WHERE id='bc5d36f1-cc42-4d7d-9c84-a156115be272';
DELETE FROM model_catalog WHERE id='de2a634d-6c67-458b-94bc-a760be142c74' AND doc->>'version'='1';
DELETE FROM catalog_sync WHERE provider='typesafe' AND version=0 AND status='never' AND NOT automatic_enabled AND next_sync_at IS NULL;
DELETE FROM provider_credentials WHERE provider='typesafe' AND version=0;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION catalog_change_source(provider text,doc jsonb) RETURNS text LANGUAGE sql IMMUTABLE AS $$
 SELECT CASE WHEN doc->'current_price'->>'source_url' LIKE 'https://%' THEN doc->'current_price'->>'source_url'
  WHEN provider='openai' THEN 'https://developers.openai.com/api/docs/models'
  WHEN provider='anthropic' THEN 'https://platform.claude.com/docs/en/models/overview'
  WHEN provider='liquid' THEN 'https://www.liquid.ai/models'
  ELSE 'https://openrouter.ai/models' END;
$$;
-- +goose StatementEnd
ALTER TABLE anonymous_ai_costs DROP CONSTRAINT anonymous_ai_costs_provider_check;
ALTER TABLE anonymous_ai_costs ADD CONSTRAINT anonymous_ai_costs_provider_check CHECK(provider IN ('liquid','openrouter','openai','anthropic'));
ALTER TABLE ai_calls DROP CONSTRAINT ai_calls_provider_check;
ALTER TABLE ai_calls ADD CONSTRAINT ai_calls_provider_check CHECK(provider IN ('liquid','openrouter','openai','anthropic'));
ALTER TABLE model_catalog_changes DROP CONSTRAINT model_catalog_changes_provider_check;
ALTER TABLE model_catalog_changes ADD CONSTRAINT model_catalog_changes_provider_check CHECK(provider IN ('liquid','openrouter','openai','anthropic'));
ALTER TABLE catalog_sync DROP CONSTRAINT catalog_sync_provider_check;
ALTER TABLE catalog_sync ADD CONSTRAINT catalog_sync_provider_check CHECK(provider IN ('liquid','openrouter','openai','anthropic'));
ALTER TABLE model_catalog DROP CONSTRAINT model_catalog_provider_check;
ALTER TABLE model_catalog ADD CONSTRAINT model_catalog_provider_check CHECK(provider IN ('liquid','openrouter','openai','anthropic'));
ALTER TABLE provider_credentials DROP CONSTRAINT provider_credentials_provider_check;
ALTER TABLE provider_credentials ADD CONSTRAINT provider_credentials_provider_check CHECK(provider IN ('liquid','openrouter','openai','anthropic','resend','clerk_webhook','resend_webhook','gmail_oauth','outlook_oauth','clerk_backend','healthchecks','posthog','onesignal'));
