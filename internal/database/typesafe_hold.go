package database

import (
	"context"
	"errors"
	"time"

	"github.com/enjoydarts/cycrio/internal/airuntime"
	"github.com/enjoydarts/cycrio/internal/modelcatalog"
	"github.com/jackc/pgx/v5"
)

func typeSafeHold(ctx context.Context, q runtimeQuery, profile airuntime.Profile) (string, error) {
	if profile.Primary.Provider != modelcatalog.TypeSafeProvider {
		return "", nil
	}
	var reason string
	err := q.QueryRow(ctx, `SELECT reason FROM typesafe_provider_holds WHERE credential_id=$1 AND (retry_at IS NULL OR retry_at>clock_timestamp())`, profile.Primary.CredentialID).Scan(&reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return reason, processingError(err)
}

// A hold insertion and the final pre-call check serialize on the credential,
// including when there is no hold row yet. Concurrent authorized starts can
// share the lock and finish recording their results after a hold is observed.
func lockTypeSafeHold(ctx context.Context, tx pgx.Tx, credentialID string, writing bool) error {
	query := `SELECT pg_advisory_xact_lock_shared(hashtextextended($1,0))`
	if writing {
		query = `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`
	}
	_, err := tx.Exec(ctx, query, "cycrio:typesafe-hold:"+credentialID)
	return err
}

func updateTypeSafeHold(ctx context.Context, tx pgx.Tx, call airuntime.Call, in airuntime.CallUpdate) error {
	if call.Provider != modelcatalog.TypeSafeProvider {
		return nil
	}
	cleared := in.Outcome == "success" && call.Scope == "admin_test"
	insufficientBalance := in.Outcome == "typesafe_insufficient_balance" && in.HTTPStatus == 402
	rateLimited := in.Outcome == "typesafe_rate_limited" && in.HTTPStatus == 429 && !in.Usage.Present
	if !cleared && !insufficientBalance && !rateLimited {
		return nil
	}
	if err := lockTypeSafeHold(ctx, tx, call.CredentialID, true); err != nil {
		return runtimeError(err)
	}
	switch {
	case cleared:
		_, err := tx.Exec(ctx, `DELETE FROM typesafe_provider_holds WHERE credential_id=$1`, call.CredentialID)
		return typeSafeHoldError(err)
	case insufficientBalance:
		_, err := tx.Exec(ctx, `INSERT INTO typesafe_provider_holds(credential_id,reason) VALUES($1,'typesafe_insufficient_balance')
 ON CONFLICT(credential_id) DO UPDATE SET reason=excluded.reason,retry_at=NULL`, call.CredentialID)
		return typeSafeHoldError(err)
	case rateLimited:
		delay := in.RetryAfter
		if delay <= 0 {
			delay = time.Minute
		}
		seconds := (delay-1)/time.Second + 1
		_, err := tx.Exec(ctx, `INSERT INTO typesafe_provider_holds(credential_id,reason,retry_at) VALUES($1,'typesafe_rate_limited',clock_timestamp()+$2::bigint*interval '1 second')
 ON CONFLICT(credential_id) DO UPDATE SET retry_at=greatest(typesafe_provider_holds.retry_at,excluded.retry_at)
 WHERE typesafe_provider_holds.reason='typesafe_rate_limited'`, call.CredentialID, int64(seconds))
		return typeSafeHoldError(err)
	}
	return nil
}

func typeSafeHoldError(err error) error {
	if err != nil {
		return runtimeError(err)
	}
	return nil
}
