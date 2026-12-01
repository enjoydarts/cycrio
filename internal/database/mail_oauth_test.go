//go:build integration

package database

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/enjoydarts/cycrio/internal/credentials"
	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/enjoydarts/cycrio/internal/mailoauth"
	"github.com/enjoydarts/cycrio/internal/secretstore"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"path/filepath"
	"testing"
	"time"
)

func TestMailOAuthStateIsEncryptedSingleUseAndOwnerBound(t *testing.T) {
	identity, pool := testStore(t)
	ctx := context.Background()
	owner, e := identity.AllowIdentity(ctx, "https://oauth.example.test", "owner", true)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "keys.json")
	if e = secretstore.Initialize(path); e != nil {
		t.Fatal(e)
	}
	keys, e := secretstore.Load(path)
	if e != nil {
		t.Fatal(e)
	}
	cs := credentials.NewService(NewCredentialRepository(pool), keys)
	config, _ := json.Marshal(mailoauth.Config{ClientID: "dummy-client", ClientSecret: "dummy-secret", RedirectURI: "http://localhost:8090/v1/mail/oauth/callback/gmail", ProjectID: "synthetic-gmail", Standard: true})
	if _, e = cs.Put(ctx, owner.ID, mailoauth.GmailMCPCredentialProvider, 0, string(config)); e != nil {
		t.Fatal(e)
	}
	r := NewMailOAuthRepository(pool, keys)
	client, e := r.ActiveClient(ctx, "gmail")
	if e != nil {
		t.Fatal(e)
	}
	p := mailoauth.Pending{OwnerID: owner.ID, AccountID: uuid.NewString(), Provider: "gmail", Label: "Gmail", ClientID: client, Verifier: "private-verifier", GmailMCPProject: "synthetic-gmail", ExpiresAt: time.Now().Add(time.Minute)}
	if e = r.SavePending(ctx, "hash-state", "hash-browser", p); e != nil {
		t.Fatal(e)
	}
	var encrypted []byte
	if e = pool.QueryRow(ctx, `SELECT ciphertext FROM mail_oauth_pending WHERE state_hash='hash-state'`).Scan(&encrypted); e != nil {
		t.Fatal(e)
	}
	if json.Valid(encrypted) {
		t.Fatal("plaintext pending stored")
	}
	if _, e = r.ConsumePending(ctx, "gmail", "hash-state", "wrong-browser"); !errors.Is(e, mailaccounts.ErrNotFound) {
		t.Fatal("wrong browser accepted", e)
	}
	got, e := r.ConsumePending(ctx, "gmail", "hash-state", "hash-browser")
	if e != nil || got.Verifier != p.Verifier || got.OwnerID != owner.ID {
		t.Fatal("pending missing", e)
	}
	if _, e = r.ConsumePending(ctx, "gmail", "hash-state", "hash-browser"); !errors.Is(e, mailaccounts.ErrNotFound) {
		t.Fatal("state replay accepted", e)
	}
	token := mailoauth.Token{AccessToken: "dummy-access", RefreshToken: "dummy-refresh", Expiry: time.Now().Add(time.Hour), GmailSubject: "synthetic-subject"}
	if e = r.SaveConnection(ctx, p, token); e != nil {
		t.Fatal(e)
	}
	list, e := NewMailAccountRepository(pool).List(ctx, owner.ID)
	if e != nil || len(list) != 1 || list[0].Provider != "gmail" {
		t.Fatal("OAuth account not saved", e)
	}
	if e = r.SaveConnection(ctx, p, token); !errors.Is(e, mailaccounts.ErrConflict) {
		t.Fatal("callback raced expected version", e)
	}
	var v mailaccounts.CredentialVersion
	if e = pool.QueryRow(ctx, `SELECT id,owner_id,account_id,version,key_id,ciphertext FROM mail_account_credentials WHERE account_id=$1`, p.AccountID).Scan(&v.ID, &v.OwnerID, &v.AccountID, &v.Version, &v.Envelope.KeyID, &v.Envelope.Ciphertext); e != nil {
		t.Fatal(e)
	}
	t.Run("token callback can resolve a credential from a one-connection pool", func(t *testing.T) {
		config := pool.Config().Copy()
		config.MaxConns, config.MinConns = 1, 0
		limited, err := pgxpool.NewWithConfig(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		defer limited.Close()
		bounded, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, err = NewMailOAuthRepository(limited, keys).WithConnection(bounded, v, func(s mailaccounts.ConnectionSecret) (mailaccounts.ConnectionSecret, error) {
			var value int
			err := limited.QueryRow(bounded, `SELECT 1`).Scan(&value)
			if err == nil && value != 1 {
				t.Error("invalid callback result")
			}
			return s, err
		})
		if err != nil {
			t.Fatalf("OAuth callback exhausted its own caller pool: %v", err)
		}
		parallel, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		results := make(chan error, 4)
		start := make(chan struct{})
		for range 4 {
			go func() {
				<-start
				_, err := NewMailOAuthRepository(limited, keys).WithConnection(parallel, v, func(s mailaccounts.ConnectionSecret) (mailaccounts.ConnectionSecret, error) {
					var value int
					err := limited.QueryRow(parallel, `SELECT 1`).Scan(&value)
					return s, err
				})
				results <- err
			}()
		}
		close(start)
		for range 4 {
			if err := <-results; err != nil {
				t.Errorf("並列OAuth処理が接続を待ち合った: %v", err)
			}
		}
	})
	secret, e := r.WithConnection(ctx, v, func(s mailaccounts.ConnectionSecret) (mailaccounts.ConnectionSecret, error) {
		if string(s.Password) != "dummy-refresh" {
			t.Fatal("refresh unavailable")
		}
		s.Password = []byte("rotated-refresh")
		return s, nil
	})
	if e != nil || string(secret.Password) != "rotated-refresh" || secret.GmailMCPProject != p.GmailMCPProject || secret.GmailSubject != token.GmailSubject {
		t.Fatal("refresh update", e)
	}
	for _, update := range []func(mailaccounts.ConnectionSecret) mailaccounts.ConnectionSecret{
		func(s mailaccounts.ConnectionSecret) mailaccounts.ConnectionSecret {
			s.GmailSubject = "different-subject"
			return s
		},
		func(s mailaccounts.ConnectionSecret) mailaccounts.ConnectionSecret {
			s.GmailMCPProject = "different-project"
			return s
		},
	} {
		if _, e = r.WithConnection(ctx, v, func(s mailaccounts.ConnectionSecret) (mailaccounts.ConnectionSecret, error) { return update(s), nil }); !errors.Is(e, mailaccounts.ErrUnavailable) {
			t.Fatal("token rotation changed binding", e)
		}
	}
	accounts := NewMailAccountRepository(pool)
	disconnected, e := accounts.Disconnect(ctx, owner.ID, p.AccountID, list[0].Version)
	if e != nil {
		t.Fatal(e)
	}
	called := false
	if _, e = r.WithConnection(ctx, v, func(s mailaccounts.ConnectionSecret) (mailaccounts.ConnectionSecret, error) {
		called = true
		return s, nil
	}); !errors.Is(e, mailaccounts.ErrNotFound) || called {
		t.Fatal("disconnected credentials revived", e)
	}
	reconnect := p
	reconnect.ExpectedVersion = disconnected.Version
	if e = r.SavePending(ctx, "late-state", "late-browser", reconnect); e != nil {
		t.Fatal(e)
	}
	if e = accounts.Remove(ctx, owner.ID, p.AccountID, disconnected.Version); e != nil {
		t.Fatal(e)
	}
	if _, e = r.ConsumePending(ctx, "gmail", "late-state", "late-browser"); !errors.Is(e, mailaccounts.ErrNotFound) {
		t.Fatal("removed connection allowed a late code exchange", e)
	}
	if e = r.SaveConnection(ctx, reconnect, token); !errors.Is(e, mailaccounts.ErrNotFound) {
		t.Fatal("late callback revived a removed connection", e)
	}
	reconnect.ExpectedVersion++
	if e = r.SavePending(ctx, "removed-state", "removed-browser", reconnect); !errors.Is(e, mailaccounts.ErrNotFound) {
		t.Fatal("removed connection accepted new OAuth authorization", e)
	}
	p.AccountID = uuid.NewString()
	if e = r.SavePending(ctx, "stop-state", "stop-browser", p); e != nil {
		t.Fatal(e)
	}
	if e = identity.SetUserState(ctx, owner.ID, "deleting"); e != nil {
		t.Fatal(e)
	}
	if _, e = r.ConsumePending(ctx, "gmail", "stop-state", "stop-browser"); !errors.Is(e, mailaccounts.ErrNotFound) {
		t.Fatal("stopped owner consumed state", e)
	}
}

func TestGmailMCPOAuthCannotAdoptLegacyOrDifferentAccount(t *testing.T) {
	identity, pool := testStore(t)
	ctx := context.Background()
	owner, err := identity.AllowIdentity(ctx, "https://oauth-mcp.example.test", "owner", true)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "keys.json")
	if err := secretstore.Initialize(path); err != nil {
		t.Fatal(err)
	}
	keys, err := secretstore.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	credentialsService := credentials.NewService(NewCredentialRepository(pool), keys)
	legacyConfig, _ := json.Marshal(mailoauth.Config{ClientID: "legacy-client", ClientSecret: "legacy-secret", RedirectURI: "https://example.test/v1/mail/oauth/callback/gmail"})
	if _, err := credentialsService.Put(ctx, owner.ID, "gmail_oauth", 0, string(legacyConfig)); err != nil {
		t.Fatal(err)
	}
	var legacyClient string
	if err := pool.QueryRow(ctx, `SELECT id FROM credential_versions WHERE provider='gmail_oauth' AND state='active'`).Scan(&legacyClient); err != nil {
		t.Fatal(err)
	}
	accounts := NewMailAccountRepository(pool)
	repo := NewMailOAuthRepository(pool, keys)
	if _, err := repo.ActiveClient(ctx, "gmail"); !errors.Is(err, mailaccounts.ErrNotFound) {
		t.Fatal("legacy client made Gmail MCP ready", err)
	}
	config, _ := json.Marshal(mailoauth.Config{ClientID: "mcp-client", ClientSecret: "mcp-secret", RedirectURI: "https://example.test/v1/mail/oauth/callback/gmail", ProjectID: "synthetic-gmail", Standard: true})
	if _, err := credentialsService.Put(ctx, owner.ID, mailoauth.GmailMCPCredentialProvider, 0, string(config)); err != nil {
		t.Fatal(err)
	}
	client, err := repo.ActiveClient(ctx, "gmail")
	if err != nil || client == legacyClient {
		t.Fatal("wrong current client", err)
	}
	legacy := mailaccounts.CredentialVersion{ID: uuid.NewString(), OwnerID: owner.ID, AccountID: uuid.NewString(), Version: 1, Provider: "gmail"}
	plain, _ := json.Marshal(mailaccounts.ConnectionSecret{Provider: "gmail", Login: []byte("gmail"), Password: []byte("synthetic-legacy-refresh"), OAuthClientID: legacyClient})
	legacy.Envelope, err = keys.Seal(plain, mailaccounts.CredentialAAD(legacy))
	clear(plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Save(ctx, owner.ID, legacy.AccountID, 0, "Legacy", legacy); err != nil {
		t.Fatal(err)
	}
	p := mailoauth.Pending{OwnerID: owner.ID, AccountID: legacy.AccountID, Provider: "gmail", Label: "Synthetic", ClientID: client, GmailMCPProject: "synthetic-gmail", ExpectedVersion: 1, ExpiresAt: time.Now().Add(time.Minute)}
	token := mailoauth.Token{AccessToken: "synthetic-access", RefreshToken: "synthetic-refresh", Expiry: time.Now().Add(time.Hour), GmailSubject: "same-subject"}
	if err := repo.SavePending(ctx, "legacy-reconnect", "browser", p); !errors.Is(err, mailaccounts.ErrConflict) {
		t.Fatal("legacy reconnect was allowed", err)
	}
	if err := repo.SaveConnection(ctx, p, token); !errors.Is(err, mailaccounts.ErrConflict) {
		t.Fatal("legacy identity was replaced", err)
	}
	p.AccountID, p.ExpectedVersion = uuid.NewString(), 0
	if err := repo.SaveConnection(ctx, p, token); err != nil {
		t.Fatal("new account could not be saved", err)
	}
	assertBindingVersion := func(want int64) {
		t.Helper()
		var version int64
		var gotClient string
		if err := pool.QueryRow(ctx, `SELECT account_credential_version,oauth_client_id FROM gmail_mcp_account_bindings WHERE owner_id=$1 AND account_id=$2`, p.OwnerID, p.AccountID).Scan(&version, &gotClient); err != nil || version != want || gotClient != client {
			t.Fatal("account credential and client binding were not saved atomically", version, err)
		}
	}
	assertBindingVersion(1)
	p.ExpectedVersion = 1
	if err := repo.SavePending(ctx, "mcp-reconnect", "browser", p); err != nil {
		t.Fatal("verified account could not start reauth", err)
	}
	other := token
	other.GmailSubject = "different-subject"
	if err := repo.SaveConnection(ctx, p, other); !errors.Is(err, mailaccounts.ErrConflict) {
		t.Fatal("different Gmail identity replaced account", err)
	}
	assertBindingVersion(1)
	if err := repo.SaveConnection(ctx, p, token); err != nil {
		t.Fatal("same Gmail account could not reauthorize", err)
	}
	assertBindingVersion(2)
	if _, err := credentialsService.Put(ctx, owner.ID, mailoauth.GmailMCPCredentialProvider, 1, string(config)); err != nil {
		t.Fatal(err)
	}
	p.ExpectedVersion = 2
	if err := repo.SaveConnection(ctx, p, token); !errors.Is(err, mailaccounts.ErrConflict) {
		t.Fatal("superseded credential version saved grant", err)
	}
	assertBindingVersion(2)
}

func TestMailOAuthOperationFenceRejectsInactiveOwnerAndDefersErasure(t *testing.T) {
	identity, pool := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	owner, err := identity.AllowIdentity(ctx, "https://oauth-fence.example.test", "owner", true)
	if err != nil {
		t.Fatal(err)
	}
	r := NewMailOAuthRepository(pool, nil)
	err = r.WithUserOperation(ctx, owner.ID, func(operation context.Context) error {
		tx, err := pool.Begin(operation)
		if err != nil {
			return err
		}
		defer tx.Rollback(operation)
		var locked bool
		if err = tx.QueryRow(operation, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))`, "user-erasure-fence/v1:"+owner.ID).Scan(&locked); err != nil {
			return err
		}
		if locked {
			t.Error("purge crossed OAuth exchange fence")
		}
		if _, err = tx.Exec(operation, `UPDATE users SET state='deleting' WHERE id=$1`, owner.ID); err != nil {
			return err
		}
		return tx.Commit(operation)
	})
	if err != nil {
		t.Fatal(err)
	}
	called := false
	if err = r.WithUserOperation(ctx, owner.ID, func(context.Context) error { called = true; return nil }); !errors.Is(err, mailaccounts.ErrNotFound) || called {
		t.Fatal("inactive owner exchanged token", err, called)
	}
	if err = r.WithUserOperation(ctx, uuid.NewString(), func(context.Context) error { called = true; return nil }); !errors.Is(err, mailaccounts.ErrNotFound) || called {
		t.Fatal("missing owner exchanged token", err, called)
	}
	if _, err = pool.Exec(ctx, `UPDATE users SET state='active' WHERE id=$1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("synthetic exchange failure")
	if err = r.WithUserOperation(ctx, owner.ID, func(context.Context) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatal("exchange failure replaced", err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var locked bool
	if err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))`, "user-erasure-fence/v1:"+owner.ID).Scan(&locked); err != nil || !locked {
		t.Fatal("finished exchange retained fence", err, locked)
	}
}
