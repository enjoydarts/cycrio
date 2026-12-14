-- +goose Up
CREATE TABLE user_logo_preferences (
    owner_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    automatic_search boolean NOT NULL DEFAULT false
);

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM user_logo_preferences) THEN
  RAISE EXCEPTION 'service logo search preferences must be retained';
 END IF;
END $$;
-- +goose StatementEnd
DROP TABLE user_logo_preferences;
