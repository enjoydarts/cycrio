-- +goose Up
ALTER TABLE mail_accounts ADD COLUMN removed_at timestamptz;
ALTER TABLE mail_accounts ADD CONSTRAINT mail_account_removed_state CHECK (removed_at IS NULL OR state='disconnected');
ALTER TABLE mail_accounts DROP CONSTRAINT mail_connection_transport;
ALTER TABLE mail_accounts ADD CONSTRAINT mail_connection_transport CHECK (
 (provider='imap' AND removed_at IS NULL AND host<>'' AND port IN (143,993)) OR
 ((provider<>'imap' OR removed_at IS NOT NULL) AND host='' AND port=0)
);

-- Past jobs reference the credential row, so retain its ID without the secret.
ALTER TABLE mail_account_credentials ALTER COLUMN key_id DROP NOT NULL, ALTER COLUMN ciphertext DROP NOT NULL;
ALTER TABLE mail_account_credentials ADD CONSTRAINT mail_account_credentials_envelope CHECK (
 (key_id IS NOT NULL AND ciphertext IS NOT NULL) OR
 (state='disabled' AND key_id IS NULL AND ciphertext IS NULL)
);
ALTER TABLE mail_account_audit DROP CONSTRAINT mail_account_audit_action_check;
ALTER TABLE mail_account_audit ADD CONSTRAINT mail_account_audit_action_check CHECK (
 action IN ('account_saved','account_disconnected','account_removed','probe_requested','folders_selected')
);

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM mail_accounts WHERE removed_at IS NOT NULL) THEN
  RAISE EXCEPTION 'Cannot reverse mail account removals';
 END IF;
END;
$$;
-- +goose StatementEnd
ALTER TABLE mail_account_audit DROP CONSTRAINT mail_account_audit_action_check;
ALTER TABLE mail_account_audit ADD CONSTRAINT mail_account_audit_action_check CHECK (
 action IN ('account_saved','account_disconnected','probe_requested','folders_selected')
);
ALTER TABLE mail_account_credentials DROP CONSTRAINT mail_account_credentials_envelope;
ALTER TABLE mail_account_credentials ALTER COLUMN key_id SET NOT NULL, ALTER COLUMN ciphertext SET NOT NULL;
ALTER TABLE mail_accounts DROP CONSTRAINT mail_connection_transport;
ALTER TABLE mail_accounts ADD CONSTRAINT mail_connection_transport CHECK (
 (provider='imap' AND host<>'' AND port IN (143,993)) OR (provider<>'imap' AND host='' AND port=0)
);
ALTER TABLE mail_accounts DROP CONSTRAINT mail_account_removed_state, DROP COLUMN removed_at;
