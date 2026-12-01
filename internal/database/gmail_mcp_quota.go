package database

import (
	"context"
	"errors"
	"regexp"
	"time"
	_ "time/tzdata"

	"github.com/enjoydarts/cycrio/internal/diagnostics"
	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/jackc/pgx/v5"
)

const defaultGmailMCPDailyLimit = 4500

var gmailMCPProjectID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)

func gmailMCPQuotaDay(now time.Time) (string, time.Time, error) {
	location, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return "", time.Time{}, err
	}
	local := now.In(location)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	return start.Format(time.DateOnly), start.AddDate(0, 0, 1).UTC(), nil
}

// ReserveGmailMCPQuota checks connection and platform credential version just
// before each Google tool request. Workers and accounts serialize on the
// project bucket. The owner bucket intentionally shares a limit across a
// Cycrio owner's linked Gmail accounts without persisting Google identifiers.
func (r *MailOAuthRepository) ReserveGmailMCPQuota(ctx context.Context, v mailaccounts.CredentialVersion, clientID, project string, limit, daily, minute int) error {
	if limit == 0 {
		limit = defaultGmailMCPDailyLimit
	}
	if !gmailMCPProjectID.MatchString(project) || !runtimeID(clientID) || limit < 1 || limit > 5000 || daily < 1 || daily > 10 || minute < 1 || minute > 700 {
		return mailaccounts.AdapterError{Code: "credentials_unavailable"}
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	defer tx.Rollback(ctx)
	var active bool
	err = tx.QueryRow(ctx, `SELECT true FROM users u JOIN mail_accounts a ON a.owner_id=u.id JOIN mail_account_credentials c ON c.account_id=a.id AND c.owner_id=u.id
 JOIN gmail_mcp_account_bindings b ON b.account_id=a.id AND b.owner_id=u.id AND b.account_credential_version=c.version AND b.oauth_client_id=$5
 WHERE u.id=$1 AND u.state='active' AND a.id=$2 AND a.provider='gmail' AND a.state<>'disconnected' AND a.removed_at IS NULL
 AND c.id=$3 AND c.version=$4 AND a.credential_version=c.version AND c.state='active' FOR SHARE OF u,a,c,b`, v.OwnerID, v.AccountID, v.ID, v.Version, clientID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return mailaccounts.AdapterError{Code: "reauthorization_required"}
	}
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	err = tx.QueryRow(ctx, `SELECT true FROM provider_credentials p JOIN credential_versions c USING(provider)
 WHERE p.provider='gmail_mcp_oauth' AND p.state='configured' AND p.version=c.version AND c.id=$1 AND c.state='active' FOR SHARE OF p,c`, clientID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return mailaccounts.AdapterError{Code: "reauthorization_required"}
	}
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	if err = reserveGmailMCPUsage(ctx, tx, v.OwnerID, project, limit, daily, minute); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return nil
}

func reserveGmailMCPUsage(ctx context.Context, tx pgx.Tx, owner, project string, limit, daily, minute int) error {
	if _, err := tx.Exec(ctx, `INSERT INTO gmail_mcp_project_usage(project_id,pacific_day,minute_at)
 VALUES($1,'1970-01-01','1970-01-01 00:00:00+00') ON CONFLICT DO NOTHING`, project); err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	var savedDay string
	var dailyUsed, projectMinuteUsed int
	var minuteAt time.Time
	var retryAt *time.Time
	if err := tx.QueryRow(ctx, `SELECT pacific_day::text,daily_units,minute_at,minute_units,retry_at FROM gmail_mcp_project_usage WHERE project_id=$1 FOR UPDATE`, project).Scan(&savedDay, &dailyUsed, &minuteAt, &projectMinuteUsed, &retryAt); err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	day, reset, err := gmailMCPQuotaDay(now)
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	currentMinute := now.UTC().Truncate(time.Minute)
	if savedDay != day {
		dailyUsed = 0
	}
	if !minuteAt.Equal(currentMinute) {
		projectMinuteUsed = 0
	}
	if dailyUsed+daily > limit {
		return gmailQuotaWait(reset)
	}
	if retryAt != nil && retryAt.After(now) {
		return gmailQuotaWait(*retryAt)
	}
	if projectMinuteUsed+minute > 1200000 {
		return gmailQuotaWait(currentMinute.Add(time.Minute))
	}
	var used int
	err = tx.QueryRow(ctx, `INSERT INTO gmail_mcp_owner_usage(project_id,owner_id,minute_at,minute_units) VALUES($1,$2,$3,$4)
 ON CONFLICT(project_id,owner_id) DO UPDATE SET minute_at=excluded.minute_at,
 minute_units=CASE WHEN gmail_mcp_owner_usage.minute_at=excluded.minute_at THEN gmail_mcp_owner_usage.minute_units+excluded.minute_units ELSE excluded.minute_units END
 WHERE gmail_mcp_owner_usage.minute_at<>excluded.minute_at OR gmail_mcp_owner_usage.minute_units+excluded.minute_units<=15000 RETURNING minute_units`, project, owner, currentMinute, minute).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return gmailQuotaWait(currentMinute.Add(time.Minute))
	}
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	_, err = tx.Exec(ctx, `UPDATE gmail_mcp_project_usage SET pacific_day=$2::text::date,daily_units=$3,minute_at=$4,minute_units=$5,
 retry_at=CASE WHEN retry_at>$6 THEN retry_at ELSE NULL END WHERE project_id=$1`, project, day, dailyUsed+daily, currentMinute, projectMinuteUsed+minute, now)
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return nil
}

func gmailQuotaWait(retryAt time.Time) mailaccounts.AdapterError {
	return mailaccounts.AdapterError{Code: "gmail_mcp_quota_exceeded", RetryAt: retryAt}
}

func (r *MailOAuthRepository) ObserveGmailMCPQuota(ctx context.Context, project string, retryAfter time.Duration, exhausted bool) error {
	if !gmailMCPProjectID.MatchString(project) {
		return mailaccounts.ErrInvalid
	}
	var now time.Time
	if err := r.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	until := now.Add(retryAfter)
	if retryAfter <= 0 {
		until = now.Add(time.Minute)
		if exhausted {
			_, reset, err := gmailMCPQuotaDay(now)
			if err != nil {
				return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
			}
			until = reset
		}
	}
	_, err := r.pool.Exec(ctx, `INSERT INTO gmail_mcp_project_usage(project_id,pacific_day,minute_at,retry_at) VALUES($1,'1970-01-01','1970-01-01 00:00:00+00',$2)
 ON CONFLICT(project_id) DO UPDATE SET retry_at=greatest(gmail_mcp_project_usage.retry_at,excluded.retry_at)`, project, until)
	if err != nil {
		return diagnostics.Wrap(mailaccounts.ErrUnavailable, err)
	}
	return nil
}

func deferGmailSyncQuota(ctx context.Context, tx pgx.Tx, w lockedSync, retryAt time.Time) error {
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return processingError(err)
	}
	if retryAt.IsZero() {
		_, reset, err := gmailMCPQuotaDay(now)
		if err != nil {
			return processingError(err)
		}
		retryAt = reset
	} else if !retryAt.After(now) {
		retryAt = now.Add(5 * time.Second)
	}
	_, err := tx.Exec(ctx, `UPDATE mail_automations SET reason='gmail_mcp_quota_exceeded',retry_after=$2,next_check_at=$2,
 retry_lane=$3,retry_window_index=$4,updated_at=clock_timestamp() WHERE id=$1`, w.automation, retryAt, w.mode, w.window)
	return processingError(err)
}

func markGmailNeedsReauth(ctx context.Context, tx pgx.Tx, owner, account string) error {
	_, err := tx.Exec(ctx, `UPDATE mail_accounts SET state='needs_reauth',version=version+1,last_error='reauthorization_required',updated_at=clock_timestamp()
 WHERE owner_id=$1 AND id=$2 AND provider='gmail' AND state IN ('ready','unverified')`, owner, account)
	return processingError(err)
}
