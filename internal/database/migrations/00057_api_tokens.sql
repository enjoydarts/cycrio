-- +goose Up
CREATE TABLE api_tokens (
    id uuid PRIMARY KEY,
    owner_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX api_tokens_owner ON api_tokens (owner_id, created_at DESC, id DESC);

-- +goose Down
LOCK TABLE api_tokens IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM api_tokens) THEN
        RAISE EXCEPTION 'API tokens must be preserved before rollback';
    END IF;
END $$;
-- +goose StatementEnd
DROP TABLE api_tokens;
