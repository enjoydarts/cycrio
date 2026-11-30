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
	config, _ := json.Marshal(mailoauth.Config{ClientID: "dummy-client", ClientSecret: "dummy-secret", RedirectURI: "http://localhost:8090/v1/mail/oauth/callback/gmail"})
	if _, e = cs.Put(ctx, owner.ID, "gmail_oauth", 0, string(config)); e != nil {
		t.Fatal(e)
	}
	r := NewMailOAuthRepository(pool, keys)
	client, e := r.ActiveClient(ctx, "gmail")
	if e != nil {
		t.Fatal(e)
	}
	p := mailoauth.Pending{OwnerID: owner.ID, AccountID: uuid.NewString(), Provider: "gmail", Label: "Gmail", ClientID: client, Verifier: "private-verifier", ExpiresAt: time.Now().Add(time.Minute)}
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
	token := mailoauth.Token{AccessToken: "dummy-access", RefreshToken: "dummy-refresh", Expiry: time.Now().Add(time.Hour)}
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
	if e != nil || string(secret.Password) != "rotated-refresh" {
		t.Fatal("refresh update", e)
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
