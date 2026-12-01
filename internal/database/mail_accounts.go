package database

import (
	"context"
	"errors"
	"github.com/enjoydarts/cycrio/internal/diagnostics"
	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type MailAccountRepository struct{ pool *pgxpool.Pool }

var _ mailaccounts.Repository = (*MailAccountRepository)(nil)

func NewMailAccountRepository(pool *pgxpool.Pool) *MailAccountRepository {
	return &MailAccountRepository{pool}
}
func (r *MailAccountRepository) beginOwned(ctx context.Context, owner string) (pgx.Tx, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	var state string
	// Keep owner mutations serialized while permitting credential audit FK checks.
	err = tx.QueryRow(ctx, `SELECT state FROM users WHERE id=$1 FOR NO KEY UPDATE`, owner).Scan(&state)
	if err != nil || state != "active" {
		tx.Rollback(ctx)
		if errors.Is(err, pgx.ErrNoRows) || err == nil {
			return nil, mailaccounts.ErrNotFound
		}
		return nil, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return tx, nil
}

const mailAccountColumns = `id,provider,label,state,version,credential_version,checked_at,last_error,created_at,updated_at,host,port,removed_at`

func scanMailAccount(row pgx.Row) (mailaccounts.Account, error) {
	var a mailaccounts.Account
	err := row.Scan(&a.ID, &a.Provider, &a.Label, &a.State, &a.Version, &a.CredentialVersion, &a.CheckedAt, &a.LastError, &a.CreatedAt, &a.UpdatedAt, &a.Host, &a.Port, &a.RemovedAt)
	a.Folders = []mailaccounts.Folder{}
	if errors.Is(err, pgx.ErrNoRows) {
		return a, mailaccounts.ErrNotFound
	}
	if err != nil {
		return a, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return a, nil
}
func lockMailAccount(ctx context.Context, tx pgx.Tx, owner, id string, expected int64) (mailaccounts.Account, error) {
	a, err := scanMailAccount(tx.QueryRow(ctx, `SELECT `+mailAccountColumns+` FROM mail_accounts WHERE id=$1 AND owner_id=$2 AND removed_at IS NULL FOR UPDATE`, id, owner))
	if err == nil && a.Version != expected {
		return a, mailaccounts.ErrConflict
	}
	return a, err
}
func fillMailAccount(ctx context.Context, tx pgx.Tx, a *mailaccounts.Account) error {
	if a.RemovedAt != nil {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT id,name,delimiter,selectable,available,selected,display_name FROM mail_account_folders WHERE account_id=$1 ORDER BY display_name,name,id`, a.ID)
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	for rows.Next() {
		var f mailaccounts.Folder
		if err := rows.Scan(&f.ID, &f.Name, &f.Delimiter, &f.Selectable, &f.Available, &f.Selected, &f.DisplayName); err != nil {
			rows.Close()
			return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
		}
		a.Folders = append(a.Folders, f)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	p, err := scanMailProbe(tx.QueryRow(ctx, `SELECT `+mailProbeColumns+` FROM mail_account_probes p WHERE p.account_id=$1 AND p.credential_id IN (SELECT id FROM mail_account_credentials WHERE account_id=$1 AND version=$2 AND state='active') ORDER BY p.created_at DESC,p.id DESC LIMIT 1`, a.ID, a.CredentialVersion))
	if err == nil {
		a.LatestProbe = &p
	} else if !errors.Is(err, mailaccounts.ErrNotFound) {
		return err
	}
	return nil
}
func (r *MailAccountRepository) List(ctx context.Context, owner string) ([]mailaccounts.Account, error) {
	return r.list(ctx, owner, false)
}
func (r *MailAccountRepository) ListHistory(ctx context.Context, owner string) ([]mailaccounts.Account, error) {
	return r.list(ctx, owner, true)
}
func (r *MailAccountRepository) list(ctx context.Context, owner string, includeRemoved bool) ([]mailaccounts.Account, error) {
	tx, err := r.beginOwned(ctx, owner)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT `+mailAccountColumns+` FROM mail_accounts WHERE owner_id=$1 AND ($2 OR removed_at IS NULL) ORDER BY created_at,id`, owner, includeRemoved)
	if err != nil {
		return nil, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	items := []mailaccounts.Account{}
	for rows.Next() {
		a, err := scanMailAccount(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	for i := range items {
		if err := fillMailAccount(ctx, tx, &items[i]); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return items, nil
}
func auditMail(ctx context.Context, tx pgx.Tx, owner, id, action string, version int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO mail_account_audit(id,actor_id,account_id,action,version) VALUES($1,$2,$3,$4,$5)`, uuid.NewString(), owner, id, action, version)
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return nil
}
func completeMailAccount(ctx context.Context, tx pgx.Tx, owner, id, action string, version int64) (mailaccounts.Account, error) {
	if err := auditMail(ctx, tx, owner, id, action, version); err != nil {
		return mailaccounts.Account{}, err
	}
	a, err := scanMailAccount(tx.QueryRow(ctx, `SELECT `+mailAccountColumns+` FROM mail_accounts WHERE id=$1 AND owner_id=$2`, id, owner))
	if err != nil {
		return a, err
	}
	if err := fillMailAccount(ctx, tx, &a); err != nil {
		return mailaccounts.Account{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return a, nil
}
func cancelMailProbes(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `UPDATE mail_account_probes SET state='cancelled',error_code='cancelled',finished_at=now(),lease_id=NULL,lease_until=NULL WHERE account_id=$1 AND state IN ('queued','leased','running')`, id)
	return err
}
func (r *MailAccountRepository) Save(ctx context.Context, owner, id string, expected int64, label string, v mailaccounts.CredentialVersion) (mailaccounts.Account, error) {
	return r.save(ctx, owner, id, expected, label, v, nil)
}
func (r *MailAccountRepository) save(ctx context.Context, owner, id string, expected int64, label string, v mailaccounts.CredentialVersion, guard func(context.Context, pgx.Tx) error) (mailaccounts.Account, error) {
	provider := v.Provider
	if provider == "" {
		provider = "fastmail"
	}
	if expected < 0 || v.Version != expected+1 || v.OwnerID != owner || v.AccountID != id || v.Envelope.KeyID == "" || len(v.Envelope.Ciphertext) == 0 {
		return mailaccounts.Account{}, mailaccounts.ErrInvalid
	}
	tx, err := r.beginOwned(ctx, owner)
	if err != nil {
		return mailaccounts.Account{}, err
	}
	defer tx.Rollback(ctx)
	if guard != nil {
		if e := guard(ctx, tx); e != nil {
			return mailaccounts.Account{}, e
		}
	}
	existing, err := lockMailAccount(ctx, tx, owner, id, expected)
	if errors.Is(err, mailaccounts.ErrNotFound) {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM mail_accounts WHERE id=$1)`, id).Scan(&exists); err != nil {
			return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
		}
		if exists {
			return mailaccounts.Account{}, mailaccounts.ErrNotFound
		}
		if expected != 0 {
			return mailaccounts.Account{}, mailaccounts.ErrConflict
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM mail_accounts WHERE owner_id=$1 AND removed_at IS NULL`, owner).Scan(&count); err != nil {
			return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
		}
		if count >= 10 {
			return mailaccounts.Account{}, mailaccounts.ErrConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO mail_accounts(id,owner_id,label,state,version,credential_version,provider,host,port) VALUES($1,$2,$3,'unverified',1,$4,$5,$6,$7)`, id, owner, label, v.Version, provider, v.Host, v.Port)
	} else if err == nil {
		if existing.Provider != provider {
			return mailaccounts.Account{}, mailaccounts.ErrConflict
		}
		if err := cancelMailProbes(ctx, tx, id); err != nil {
			return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM mail_account_folders WHERE account_id=$1`, id); err != nil {
			return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
		}
		_, err = tx.Exec(ctx, `UPDATE mail_accounts SET label=$2,state='unverified',version=version+1,credential_version=$3,checked_at=NULL,last_error='',updated_at=now(),host=$4,port=$5 WHERE id=$1`, id, label, v.Version, v.Host, v.Port)
	}
	if err != nil {
		if errors.Is(err, mailaccounts.ErrConflict) {
			return mailaccounts.Account{}, err
		}
		return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE mail_account_credentials SET state='superseded' WHERE account_id=$1 AND state='active'`, id); err != nil {
		return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO mail_account_credentials(id,account_id,owner_id,version,key_id,ciphertext,state) VALUES($1,$2,$3,$4,$5,$6,'active')`, v.ID, id, owner, v.Version, v.Envelope.KeyID, v.Envelope.Ciphertext); err != nil {
		return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return completeMailAccount(ctx, tx, owner, id, "account_saved", expected+1)
}
func (r *MailAccountRepository) Disconnect(ctx context.Context, owner, id string, expected int64) (mailaccounts.Account, error) {
	tx, err := r.beginOwned(ctx, owner)
	if err != nil {
		return mailaccounts.Account{}, err
	}
	defer tx.Rollback(ctx)
	a, err := lockMailAccount(ctx, tx, owner, id, expected)
	if err != nil {
		return mailaccounts.Account{}, err
	}
	if a.State == "disconnected" {
		return mailaccounts.Account{}, mailaccounts.ErrConflict
	}
	if err := cancelMailProbes(ctx, tx, id); err != nil {
		return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	for _, query := range []string{`UPDATE mail_account_credentials SET state='disabled' WHERE account_id=$1`, `DELETE FROM mail_account_folders WHERE account_id=$1`, `UPDATE mail_accounts SET state='disconnected',version=version+1,checked_at=NULL,last_error='',updated_at=now() WHERE id=$1`} {
		if _, err := tx.Exec(ctx, query, id); err != nil {
			return mailaccounts.Account{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
		}
	}
	return completeMailAccount(ctx, tx, owner, id, "account_disconnected", expected+1)
}

func (r *MailAccountRepository) Remove(ctx context.Context, owner, id string, expected int64) error {
	tx, err := r.beginOwned(ctx, owner)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	account, err := scanMailAccount(tx.QueryRow(ctx, `SELECT `+mailAccountColumns+` FROM mail_accounts WHERE id=$1 AND owner_id=$2 FOR UPDATE`, id, owner))
	if err != nil {
		return err
	}
	if account.RemovedAt != nil && account.Version-1 == expected {
		return nil
	}
	if account.RemovedAt != nil || account.State != "disconnected" || account.Version != expected {
		return mailaccounts.ErrConflict
	}
	if _, err := tx.Exec(ctx, `UPDATE mail_account_credentials SET key_id=NULL,ciphertext=NULL,state='disabled' WHERE owner_id=$1 AND account_id=$2`, owner, id); err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE mail_accounts SET host='',port=0,removed_at=now(),updated_at=now(),version=version+1 WHERE owner_id=$1 AND id=$2`, owner, id); err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	if err := auditMail(ctx, tx, owner, id, "account_removed", expected+1); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return nil
}
