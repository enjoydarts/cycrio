package database

import (
	"context"
	"errors"

	"github.com/enjoydarts/cycrio/internal/mailoauth"
	"github.com/jackc/pgx/v5"
)

const currentGmailMCPBinding = `FROM gmail_mcp_account_bindings binding
 JOIN mail_account_credentials token ON token.owner_id=binding.owner_id AND token.account_id=binding.account_id
  AND token.version=binding.account_credential_version AND token.state='active'
 JOIN credential_versions oauth_client ON oauth_client.id=binding.oauth_client_id AND oauth_client.state='active'
 JOIN provider_credentials oauth_provider ON oauth_provider.provider=oauth_client.provider AND oauth_provider.version=oauth_client.version
  AND oauth_provider.provider='` + mailoauth.GmailMCPCredentialProvider + `' AND oauth_provider.state='configured'
 WHERE binding.owner_id=source_account.owner_id AND binding.account_id=source_account.id AND binding.account_credential_version=source_account.credential_version`

func lockGmailMCPProvider(ctx context.Context, q runtimeQuery) (bool, error) {
	var configured bool
	err := q.QueryRow(ctx, `SELECT true FROM provider_credentials WHERE provider=$1 AND state='configured' FOR SHARE`, mailoauth.GmailMCPCredentialProvider).Scan(&configured)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return configured, err
}

// The lock option is for callers already holding the owner's operation locks.
// A credential update locks the provider registry row before the version row.
func gmailMCPAccountCurrent(ctx context.Context, q runtimeQuery, owner, account string, lock bool) (bool, error) {
	lockClause := ""
	if lock {
		if configured, err := lockGmailMCPProvider(ctx, q); err != nil || !configured {
			return false, err
		}
		lockClause = ` FOR SHARE OF oauth_client`
	}
	var current bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM mail_accounts source_account
 WHERE source_account.owner_id=$1 AND source_account.id=$2 AND source_account.provider='gmail' AND source_account.removed_at IS NULL
 AND EXISTS(SELECT 1 `+currentGmailMCPBinding+lockClause+`))`, owner, account).Scan(&current)
	return current, err
}
