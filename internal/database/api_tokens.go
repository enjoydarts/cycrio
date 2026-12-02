package database

import (
	"context"
	"errors"
	"time"

	"github.com/enjoydarts/cycrio/internal/apitokens"
	"github.com/enjoydarts/cycrio/internal/diagnostics"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type APITokenRepository struct {
	pool *pgxpool.Pool
}

func NewAPITokenRepository(pool *pgxpool.Pool) *APITokenRepository {
	return &APITokenRepository{pool: pool}
}

func (r *APITokenRepository) List(ctx context.Context, owner string) ([]apitokens.Token, error) {
	ownerID, err := uuid.Parse(owner)
	if err != nil {
		return nil, apitokens.ErrInvalid
	}
	rows, err := r.pool.Query(ctx, `SELECT t.id,t.name,t.created_at
		FROM users u LEFT JOIN api_tokens t ON t.owner_id=u.id
		WHERE u.id=$1 AND u.state='active'
		ORDER BY t.created_at DESC,t.id DESC`, ownerID)
	if err != nil {
		return nil, diagnostics.Wrap(apitokens.ErrUnavailable, err)
	}
	defer rows.Close()
	listed := []apitokens.Token{}
	foundOwner := false
	for rows.Next() {
		foundOwner = true
		var id, name *string
		var createdAt *time.Time
		if err := rows.Scan(&id, &name, &createdAt); err != nil {
			return nil, diagnostics.Wrap(apitokens.ErrUnavailable, err)
		}
		if id != nil {
			listed = append(listed, apitokens.Token{ID: *id, Name: *name, CreatedAt: *createdAt})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, diagnostics.Wrap(apitokens.ErrUnavailable, err)
	}
	if !foundOwner {
		return nil, apitokens.ErrUnauthorized
	}
	return listed, nil
}

func (r *APITokenRepository) Issue(ctx context.Context, owner, name string) (apitokens.Issued, error) {
	ownerID, err := uuid.Parse(owner)
	if err != nil {
		return apitokens.Issued{}, apitokens.ErrInvalid
	}
	name, err = apitokens.NormalizeName(name)
	if err != nil {
		return apitokens.Issued{}, err
	}
	secret, digest := apitokens.GenerateSecret()
	var token apitokens.Token
	err = r.pool.QueryRow(ctx, `INSERT INTO api_tokens (id,owner_id,name,token_hash)
		SELECT $2,id,$3,$4 FROM users WHERE id=$1 AND state='active' FOR SHARE
		RETURNING id,name,created_at`, ownerID, uuid.New(), name, digest[:]).Scan(&token.ID, &token.Name, &token.CreatedAt)
	if err != nil {
		return apitokens.Issued{}, apiTokenQueryError(err)
	}
	return apitokens.Issued{Token: token, Secret: secret}, nil
}

func (r *APITokenRepository) Revoke(ctx context.Context, owner, id string) error {
	ownerID, err := uuid.Parse(owner)
	if err != nil {
		return apitokens.ErrInvalid
	}
	tokenID, err := uuid.Parse(id)
	if err != nil {
		return apitokens.ErrInvalid
	}
	var active bool
	err = r.pool.QueryRow(ctx, `WITH active_owner AS (
		SELECT id FROM users WHERE id=$1 AND state='active' FOR SHARE
	), revoked AS (
		DELETE FROM api_tokens WHERE owner_id IN (SELECT id FROM active_owner) AND id=$2
	)
	SELECT EXISTS(SELECT 1 FROM active_owner)`, ownerID, tokenID).Scan(&active)
	if err != nil {
		return diagnostics.Wrap(apitokens.ErrUnavailable, err)
	}
	if !active {
		return apitokens.ErrUnauthorized
	}
	return nil
}

func (r *APITokenRepository) Authenticate(ctx context.Context, token string) (string, error) {
	digest, err := apitokens.Digest(token)
	if err != nil {
		return "", err
	}
	var owner string
	err = r.pool.QueryRow(ctx, `SELECT t.owner_id FROM api_tokens t
		JOIN users u ON u.id=t.owner_id AND u.state='active' WHERE t.token_hash=$1`, digest[:]).Scan(&owner)
	if err != nil {
		return "", apiTokenQueryError(err)
	}
	return owner, nil
}

func apiTokenQueryError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return apitokens.ErrUnauthorized
	}
	return diagnostics.Wrap(apitokens.ErrUnavailable, err)
}
