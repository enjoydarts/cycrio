package database

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/enjoydarts/cycrio/internal/credentials"
	"github.com/enjoydarts/cycrio/internal/diagnostics"
	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/enjoydarts/cycrio/internal/mailoauth"
	"github.com/enjoydarts/cycrio/internal/secretstore"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"time"
)

type MailOAuthRepository struct {
	pool *pgxpool.Pool
	keys *secretstore.Keyring
}

func NewMailOAuthRepository(pool *pgxpool.Pool, keys *secretstore.Keyring) *MailOAuthRepository {
	return &MailOAuthRepository{pool, keys}
}

var _ mailoauth.Repository = (*MailOAuthRepository)(nil)

// WithUserOperation fences the whole OAuth exchange, including configuration
// resolution and token persistence, against erasure after pending state is consumed.
func (r *MailOAuthRepository) WithUserOperation(ctx context.Context, owner string, execute func(context.Context) error) error {
	started := false
	err := WithUserOperation(ctx, r.pool, owner, func(ctx context.Context) error {
		started = true
		return execute(ctx)
	})
	if !started {
		if err != nil {
			return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
		}
		return mailaccounts.ErrNotFound
	}
	return err
}

func (r *MailOAuthRepository) ActiveClient(ctx context.Context, provider string) (string, error) {
	var credentialProvider string
	switch provider {
	case "gmail":
		credentialProvider = mailoauth.GmailMCPCredentialProvider
	case "outlook":
		credentialProvider = "outlook_oauth"
	default:
		return "", mailaccounts.ErrInvalid
	}
	var id string
	e := r.pool.QueryRow(ctx, `SELECT v.id FROM provider_credentials p JOIN credential_versions v ON p.provider=v.provider AND p.version=v.version WHERE p.provider=$1 AND p.state='configured' AND v.state='active'`, credentialProvider).Scan(&id)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", mailaccounts.ErrNotFound
	}
	if e != nil {
		return "", diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	return id, nil
}

func (r *MailOAuthRepository) guardGmailClient(ctx context.Context, tx pgx.Tx, p mailoauth.Pending) error {
	if !mailoauth.ValidGmailMCPProject(p.GmailMCPProject) {
		return mailaccounts.ErrConflict
	}
	configured, e := lockGmailMCPProvider(ctx, tx)
	if e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if !configured {
		return mailaccounts.ErrConflict
	}
	var v credentials.CredentialVersion
	e = tx.QueryRow(ctx, `SELECT v.id,v.provider,v.version,v.key_id,v.ciphertext FROM provider_credentials p JOIN credential_versions v ON p.provider=v.provider AND p.version=v.version WHERE p.provider=$1 AND v.id=$2 AND p.state='configured' AND v.state='active' FOR SHARE OF v`, mailoauth.GmailMCPCredentialProvider, p.ClientID).Scan(&v.ID, &v.Provider, &v.Version, &v.Envelope.KeyID, &v.Envelope.Ciphertext)
	if errors.Is(e, pgx.ErrNoRows) {
		return mailaccounts.ErrConflict
	}
	if e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	raw, e := credentials.OpenVersion(r.keys, v)
	defer clear(raw)
	if e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	var c mailoauth.Config
	if json.Unmarshal(raw, &c) != nil || !mailoauth.ValidateConfig("gmail", c) {
		return mailaccounts.ErrUnavailable
	}
	if p.GmailMCPProject != c.ProjectID {
		return mailaccounts.ErrConflict
	}
	return nil
}

// An account row's earlier credential remains accessible after a disconnect.
// An unbound legacy credential cannot establish a matching Google identity.
func (r *MailOAuthRepository) guardGmailReconnect(ctx context.Context, tx pgx.Tx, p mailoauth.Pending, subject string) error {
	var previous mailaccounts.CredentialVersion
	var accountVersion int64
	previous.OwnerID, previous.AccountID, previous.Provider = p.OwnerID, p.AccountID, "gmail"
	e := tx.QueryRow(ctx, `SELECT a.version,c.id,c.version,c.key_id,c.ciphertext FROM mail_accounts a JOIN mail_account_credentials c ON c.account_id=a.id AND c.owner_id=a.owner_id AND c.version=a.credential_version WHERE a.id=$1 AND a.owner_id=$2 AND a.provider='gmail' AND a.removed_at IS NULL FOR SHARE OF c`, p.AccountID, p.OwnerID).Scan(&accountVersion, &previous.ID, &previous.Version, &previous.Envelope.KeyID, &previous.Envelope.Ciphertext)
	if errors.Is(e, pgx.ErrNoRows) {
		return mailaccounts.ErrNotFound
	}
	if e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if accountVersion != p.ExpectedVersion {
		return mailaccounts.ErrConflict
	}
	raw, e := r.keys.Open(previous.Envelope, mailaccounts.CredentialAAD(previous))
	defer clear(raw)
	if e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	var old mailaccounts.ConnectionSecret
	if json.Unmarshal(raw, &old) != nil {
		return mailaccounts.ErrUnavailable
	}
	defer clear(old.Password)
	defer clear(old.AccessToken)
	if old.Provider != "gmail" || !mailoauth.ValidGmailMCPProject(old.GmailMCPProject) || !mailoauth.ValidGmailSubject(old.GmailSubject) || subject != "" && old.GmailSubject != subject {
		return mailaccounts.ErrConflict
	}
	return nil
}

func pendingAAD(hash, owner, provider string) []byte {
	b, _ := json.Marshal([]string{"mail-oauth-pending/v1", hash, owner, provider})
	return b
}
func (r *MailOAuthRepository) SavePending(ctx context.Context, hash, browser string, p mailoauth.Pending) error {
	tx, e := NewMailAccountRepository(r.pool).beginOwned(ctx, p.OwnerID)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var owner, provider string
	var version int64
	var removed bool
	e = tx.QueryRow(ctx, `SELECT owner_id,provider,version,removed_at IS NOT NULL FROM mail_accounts WHERE id=$1 FOR UPDATE`, p.AccountID).Scan(&owner, &provider, &version, &removed)
	if e == nil && (owner != p.OwnerID || removed) {
		return mailaccounts.ErrNotFound
	}
	if e == nil && (version != p.ExpectedVersion || provider != p.Provider) {
		return mailaccounts.ErrConflict
	}
	if errors.Is(e, pgx.ErrNoRows) && p.ExpectedVersion != 0 {
		return mailaccounts.ErrConflict
	}
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if p.Provider == "gmail" {
		if e = r.guardGmailClient(ctx, tx, p); e != nil {
			return e
		}
		if p.ExpectedVersion > 0 {
			if e = r.guardGmailReconnect(ctx, tx, p, ""); e != nil {
				return e
			}
		}
	}
	var count int
	if e = tx.QueryRow(ctx, `SELECT count(*) FROM mail_oauth_pending WHERE owner_id=$1 AND expires_at>clock_timestamp()`, p.OwnerID).Scan(&count); e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if count >= 10 {
		return mailaccounts.ErrConflict
	}
	if _, e = tx.Exec(ctx, `DELETE FROM mail_oauth_pending WHERE expires_at<=clock_timestamp()`); e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	raw, e := json.Marshal(p)
	if e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	defer clear(raw)
	env, e := r.keys.Seal(raw, pendingAAD(hash, p.OwnerID, p.Provider))
	if e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if _, e = tx.Exec(ctx, `INSERT INTO mail_oauth_pending(state_hash,browser_hash,owner_id,provider,key_id,ciphertext,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7)`, hash, browser, p.OwnerID, p.Provider, env.KeyID, env.Ciphertext, p.ExpiresAt); e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if diagnosticErr := tx.Commit(ctx); diagnosticErr != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, diagnosticErr)
	}
	return nil
}
func (r *MailOAuthRepository) ConsumePending(ctx context.Context, provider, hash, browser string) (mailoauth.Pending, error) {
	tx, e := r.pool.Begin(ctx)
	if e != nil {
		return mailoauth.Pending{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	defer tx.Rollback(ctx)
	var owner string
	var env secretstore.Envelope
	// Lock the owner first, matching account mutation and stop paths.
	e = tx.QueryRow(ctx, `SELECT u.id FROM users u JOIN mail_oauth_pending p ON p.owner_id=u.id WHERE p.state_hash=$1 AND p.browser_hash=$2 AND p.provider=$3 AND p.expires_at>clock_timestamp() AND u.state='active' FOR SHARE OF u`, hash, browser, provider).Scan(&owner)
	if errors.Is(e, pgx.ErrNoRows) {
		return mailoauth.Pending{}, mailaccounts.ErrNotFound
	}
	if e != nil {
		return mailoauth.Pending{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	e = tx.QueryRow(ctx, `DELETE FROM mail_oauth_pending WHERE state_hash=$1 AND browser_hash=$2 AND provider=$3 AND expires_at>clock_timestamp() RETURNING key_id,ciphertext`, hash, browser, provider).Scan(&env.KeyID, &env.Ciphertext)
	if errors.Is(e, pgx.ErrNoRows) {
		return mailoauth.Pending{}, mailaccounts.ErrNotFound
	}
	if e != nil {
		return mailoauth.Pending{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	raw, e := r.keys.Open(env, pendingAAD(hash, owner, provider))
	defer clear(raw)
	var p mailoauth.Pending
	if e != nil {
		return mailoauth.Pending{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if e := json.Unmarshal(raw, &p); e != nil {
		return mailoauth.Pending{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if p.OwnerID != owner || p.Provider != provider {
		return mailoauth.Pending{}, mailaccounts.ErrUnavailable
	}
	var removed bool
	if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM mail_accounts WHERE owner_id=$1 AND id=$2 AND removed_at IS NOT NULL)`, owner, p.AccountID).Scan(&removed); e != nil {
		return mailoauth.Pending{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if diagnosticErr := tx.Commit(ctx); diagnosticErr != nil {
		return mailoauth.Pending{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, diagnosticErr)
	}
	if removed {
		return mailoauth.Pending{}, mailaccounts.ErrNotFound
	}
	return p, nil
}
func (r *MailOAuthRepository) SaveConnection(ctx context.Context, p mailoauth.Pending, token mailoauth.Token) error {
	v := mailaccounts.CredentialVersion{ID: uuid.NewString(), OwnerID: p.OwnerID, AccountID: p.AccountID, Version: p.ExpectedVersion + 1, Provider: p.Provider}
	secret := mailaccounts.ConnectionSecret{Provider: p.Provider, Login: []byte(p.Provider), Password: []byte(token.RefreshToken), AccessToken: []byte(token.AccessToken), ExpiresAt: token.Expiry, OAuthClientID: p.ClientID}
	defer clear(secret.Password)
	defer clear(secret.AccessToken)
	if p.Provider == "gmail" {
		if !mailoauth.ValidGmailSubject(token.GmailSubject) {
			return mailaccounts.ErrConflict
		}
		secret.GmailMCPProject, secret.GmailSubject = p.GmailMCPProject, token.GmailSubject
	}
	raw, e := json.Marshal(secret)
	if e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	defer clear(raw)
	v.Envelope, e = r.keys.Seal(raw, mailaccounts.CredentialAAD(v))
	if e != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	_, e = NewMailAccountRepository(r.pool).save(ctx, p.OwnerID, p.AccountID, p.ExpectedVersion, p.Label, v, func(ctx context.Context, tx pgx.Tx) error {
		if p.Provider == "gmail" {
			if e := r.guardGmailClient(ctx, tx, p); e != nil {
				return e
			}
			if p.ExpectedVersion > 0 {
				if e := r.guardGmailReconnect(ctx, tx, p, token.GmailSubject); e != nil {
					return e
				}
			}
			if _, e := tx.Exec(ctx, `INSERT INTO gmail_mcp_account_bindings(owner_id,account_id,account_credential_version,oauth_client_id) VALUES($1,$2,$3,$4)
 ON CONFLICT(owner_id,account_id) DO UPDATE SET account_credential_version=excluded.account_credential_version,oauth_client_id=excluded.oauth_client_id`, v.OwnerID, v.AccountID, v.Version, p.ClientID); e != nil {
				return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
			}
			return nil
		}
		var valid bool
		if e := tx.QueryRow(ctx, `SELECT v.state IN ('active','superseded') AND p.state='configured' FROM credential_versions v JOIN provider_credentials p USING(provider) WHERE v.id=$1 AND v.provider=$2 FOR SHARE OF p,v`, p.ClientID, p.Provider+"_oauth").Scan(&valid); e != nil || !valid {
			return diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
		}
		return nil
	})
	return e
}

// WithConnection serializes token rotation with disconnect/user-stop. The caller
// may refresh a token while the row lock is held; no secret escapes to a job payload.
func (r *MailOAuthRepository) WithConnection(ctx context.Context, v mailaccounts.CredentialVersion, update func(mailaccounts.ConnectionSecret) (mailaccounts.ConnectionSecret, error)) (mailaccounts.ConnectionSecret, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	// The callback resolves OAuth client credentials through the caller's pool.
	// Parallel readers must not occupy every pooled connection while one of
	// them holds the token row lock and waits for that nested lookup.
	conn, e := pgx.ConnectConfig(ctx, r.pool.Config().ConnConfig.Copy())
	if e != nil {
		return mailaccounts.ConnectionSecret{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	defer conn.Close(context.Background())
	tx, e := conn.Begin(ctx)
	if e != nil {
		return mailaccounts.ConnectionSecret{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	defer tx.Rollback(ctx)
	var env secretstore.Envelope
	var provider string
	e = tx.QueryRow(ctx, `SELECT c.key_id,c.ciphertext,a.provider FROM users u JOIN mail_accounts a ON a.owner_id=u.id JOIN mail_account_credentials c ON c.owner_id=u.id AND c.account_id=a.id WHERE u.id=$1 AND a.id=$2 AND c.id=$3 AND c.version=$4 AND a.credential_version=c.version AND c.state='active' AND u.state='active' AND a.state<>'disconnected' FOR SHARE OF u,a FOR UPDATE OF c`, v.OwnerID, v.AccountID, v.ID, v.Version).Scan(&env.KeyID, &env.Ciphertext, &provider)
	if errors.Is(e, pgx.ErrNoRows) {
		return mailaccounts.ConnectionSecret{}, mailaccounts.ErrNotFound
	}
	if e != nil {
		return mailaccounts.ConnectionSecret{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	raw, e := r.keys.Open(env, mailaccounts.CredentialAAD(v))
	defer clear(raw)
	var secret mailaccounts.ConnectionSecret
	if e != nil {
		return secret, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if e := json.Unmarshal(raw, &secret); e != nil {
		return secret, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if secret.Provider == "" {
		secret.Provider = "fastmail"
	}
	if secret.Provider != provider {
		return mailaccounts.ConnectionSecret{}, mailaccounts.ErrUnavailable
	}
	before, e := json.Marshal(secret)
	if e != nil {
		return mailaccounts.ConnectionSecret{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	defer clear(before)
	next, e := update(secret)
	if e != nil {
		return mailaccounts.ConnectionSecret{}, e
	}
	if next.Provider != secret.Provider || string(next.Login) != string(secret.Login) || next.Host != secret.Host || next.Port != secret.Port || next.OAuthClientID != secret.OAuthClientID || next.GmailMCPProject != secret.GmailMCPProject || next.GmailSubject != secret.GmailSubject {
		return mailaccounts.ConnectionSecret{}, mailaccounts.ErrUnavailable
	}
	updated, e := json.Marshal(next)
	defer clear(updated)
	if e != nil {
		return mailaccounts.ConnectionSecret{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if bytes.Equal(before, updated) {
		if diagnosticErr := tx.Commit(ctx); diagnosticErr != nil {
			return mailaccounts.ConnectionSecret{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, diagnosticErr)
		}
		return next, nil
	}
	// Keep the credential identity/version; rotating a refresh token is not a new
	// user configuration and must not invalidate the already authorized run.
	sealed, e := r.keys.Seal(updated, mailaccounts.CredentialAAD(v))
	if e != nil {
		return mailaccounts.ConnectionSecret{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if _, e = tx.Exec(ctx, `UPDATE mail_account_credentials SET key_id=$2,ciphertext=$3 WHERE id=$1`, v.ID, sealed.KeyID, sealed.Ciphertext); e != nil {
		return mailaccounts.ConnectionSecret{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, e)
	}
	if diagnosticErr := tx.Commit(ctx); diagnosticErr != nil {
		return mailaccounts.ConnectionSecret{}, diagnostics.Wrap(mailaccounts.ErrUnavailable, diagnosticErr)
	}
	return next, nil
}
