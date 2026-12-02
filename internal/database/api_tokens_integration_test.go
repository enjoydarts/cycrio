//go:build integration

package database

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/enjoydarts/cycrio/internal/apitokens"
	"github.com/enjoydarts/cycrio/internal/erasure"
	"github.com/enjoydarts/cycrio/internal/secretstore"
	"github.com/google/uuid"
)

func TestAPITokenMigrationPreservesTokensUntilOwnerDeletion(t *testing.T) {
	_, pool := testStore(t)
	ctx := context.Background()
	owner := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,state) VALUES ($1,'deleting')`, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO api_tokens (id,owner_id,name,token_hash) VALUES ($1,$2,'Example',$3)`, uuid.NewString(), owner, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	migration := automationMigrationProvider(t, pool)
	if _, err := migration.DownTo(ctx, 56); err == nil || !strings.Contains(err.Error(), "API tokens must be preserved") {
		t.Fatal("downgrade must preserve issued tokens", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, owner); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM api_tokens WHERE owner_id=$1`, owner).Scan(&count); err != nil || count != 0 {
		t.Fatalf("erased owner's token rows = %d, err = %v", count, err)
	}
	down, err := migration.Down(ctx)
	if err != nil || down.Direction != "down" || down.Source.Version != 57 {
		t.Fatalf("empty token table must allow downgrade: %v, err = %v", down, err)
	}
	results, err := migration.Up(ctx)
	assertMigrationRange(t, results, err, 57, latestMigrationVersion)
}

func TestAPITokenIssueListAuthenticateAndRevokeByOwner(t *testing.T) {
	_, pool := testStore(t)
	ctx := context.Background()
	owner, other := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,state) VALUES ($1,'active'),($2,'active')`, owner, other); err != nil {
		t.Fatal(err)
	}
	r := NewAPITokenRepository(pool)
	if got, err := r.List(ctx, owner); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("initial list = %v, err = %v", got, err)
	}
	issued, err := r.Issue(ctx, owner, "  連携スクリプト  ")
	if err != nil || issued.Secret == "" || issued.Token.Name != "連携スクリプト" || issued.Token.CreatedAt.IsZero() || uuid.Validate(issued.Token.ID) != nil {
		t.Fatalf("token issuance did not return the expected metadata and secret: %v", err)
	}
	var digest []byte
	var stored string
	if err = pool.QueryRow(ctx, `SELECT token_hash,to_jsonb(t)::text FROM api_tokens t WHERE id=$1`, issued.Token.ID).Scan(&digest, &stored); err != nil {
		t.Fatal(err)
	}
	wantDigest := sha256.Sum256([]byte(issued.Secret))
	if string(digest) != string(wantDigest[:]) || strings.Contains(stored, issued.Secret) {
		t.Fatal("stored token is not restricted to a digest and metadata")
	}
	if got, err := r.List(ctx, owner); err != nil || len(got) != 1 || got[0] != issued.Token {
		t.Fatalf("owner list = %v, err = %v", got, err)
	} else if serialized, err := json.Marshal(got); err != nil || strings.Contains(string(serialized), issued.Secret) || strings.Contains(string(serialized), "hash") {
		t.Fatalf("listed token JSON must exclude credentials: %v", err)
	}
	if got, err := r.List(ctx, other); err != nil || len(got) != 0 {
		t.Fatalf("other user's list received owner data, err = %v", err)
	}
	if err := r.Revoke(ctx, other, issued.Token.ID); err != nil {
		t.Fatal("other owner's ID must behave like a missing ID", err)
	}
	if got, err := r.Authenticate(ctx, issued.Secret); err != nil || got != owner {
		t.Fatal("other owner must not revoke an issued token", err)
	}
	secret := []byte(issued.Secret)
	if secret[len("cycrio_pat_")] == 'A' {
		secret[len("cycrio_pat_")] = 'B'
	} else {
		secret[len("cycrio_pat_")] = 'A'
	}
	if _, err := r.Authenticate(ctx, string(secret)); !errors.Is(err, apitokens.ErrUnauthorized) {
		t.Fatal("tampered token was not denied", err)
	}
	for range 2 {
		if err := r.Revoke(ctx, owner, issued.Token.ID); err != nil {
			t.Fatal("owner can safely retry revocation", err)
		}
	}
	if _, err := r.Authenticate(ctx, issued.Secret); !errors.Is(err, apitokens.ErrUnauthorized) {
		t.Fatal("revoked token was not denied", err)
	}
	if got, err := r.List(ctx, owner); err != nil || len(got) != 0 {
		t.Fatalf("revoked token is still listed: %v, err = %v", got, err)
	}
}

func TestAPITokenRequiresActiveOwnerAndIsPurgedOnErasure(t *testing.T) {
	_, pool := testStore(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "keys.json")
	if err := secretstore.Initialize(path); err != nil {
		t.Fatal(err)
	}
	keys, err := secretstore.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	const issuer, subject = "https://clerk.test.example", "user_api_token"
	store := NewStore(pool, keys)
	owner, err := store.AllowIdentity(ctx, issuer, subject, false)
	if err != nil {
		t.Fatal(err)
	}
	r := NewAPITokenRepository(pool)
	issued, err := r.Issue(ctx, owner.ID, "Script")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetUserState(ctx, owner.ID, "disabled"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Authenticate(ctx, issued.Secret); !errors.Is(err, apitokens.ErrUnauthorized) {
		t.Fatal("disabled owner's token was not denied", err)
	}
	if _, err := r.List(ctx, owner.ID); !errors.Is(err, apitokens.ErrUnauthorized) {
		t.Fatal("disabled owner can list tokens", err)
	}
	if _, err := r.Issue(ctx, owner.ID, "Disabled"); !errors.Is(err, apitokens.ErrUnauthorized) {
		t.Fatal("disabled owner can issue tokens", err)
	}
	if err := r.Revoke(ctx, owner.ID, issued.Token.ID); !errors.Is(err, apitokens.ErrUnauthorized) {
		t.Fatal("disabled owner can revoke tokens", err)
	}
	if err := store.SetUserState(ctx, owner.ID, "active"); err != nil {
		t.Fatal(err)
	}
	erasureRepo := NewErasureRepository(pool, keys)
	if _, err := erasureRepo.Request(ctx, issuer, subject, erasure.Input{RequestID: uuid.NewString(), Confirmed: true, Confirmation: "退会する"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Authenticate(ctx, issued.Secret); !errors.Is(err, apitokens.ErrUnauthorized) {
		t.Fatal("deleting owner's token was not immediately denied", err)
	}
	if n, err := erasureRepo.PurgeDue(ctx, 1); err != nil || n != 1 {
		t.Fatalf("purged users = %d, err = %v", n, err)
	}
	var retained bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM api_tokens WHERE id=$1)`, issued.Token.ID).Scan(&retained); err != nil || retained {
		t.Fatalf("erased owner's token retained = %v, err = %v", retained, err)
	}
}

func TestAPITokenMalformedInputsAreRejectedBeforeDatabaseAccess(t *testing.T) {
	ctx := context.Background()
	r := NewAPITokenRepository(nil)
	if _, err := r.Authenticate(ctx, "cycrio_pat_bad"); !errors.Is(err, apitokens.ErrUnauthorized) {
		t.Fatal("malformed secret must be denied before querying storage", err)
	}
	if _, err := r.Issue(ctx, uuid.NewString(), "\u3000"); !errors.Is(err, apitokens.ErrInvalid) {
		t.Fatal("invalid name must be rejected before querying storage", err)
	}
	if err := r.Revoke(ctx, uuid.NewString(), "bad-id"); !errors.Is(err, apitokens.ErrInvalid) {
		t.Fatal("invalid ID must be rejected before querying storage", err)
	}
}
