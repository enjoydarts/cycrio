-- +goose Up
ALTER TABLE subscriptions ADD COLUMN logo_domain text;

-- +goose Down
LOCK TABLE subscriptions IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM subscriptions WHERE logo_domain IS NOT NULL OR request_doc->>'logo_domain' IS NOT NULL) THEN
  RAISE EXCEPTION 'User supplied subscription logo domains and create requests must be preserved before rollback';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE subscriptions DROP COLUMN logo_domain;
