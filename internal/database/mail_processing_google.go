package database

import (
	"context"
	"errors"
	"time"

	"github.com/enjoydarts/cycrio/internal/airuntime"
	"github.com/enjoydarts/cycrio/internal/mailprocessing"
	"github.com/jackc/pgx/v5"
)

// The runtime profile pins both credential IDs, versions and the exact
// OpenRouter route. A policy or credential change invalidates confirmation.
func gmailEligibility(ctx context.Context, q runtimeQuery, p airuntime.Profile, policy mailprocessing.Policy, lock bool) (mailprocessing.GmailEligibility, error) {
	out := mailprocessing.GmailEligibility{ProfileID: p.ID, PolicyVersion: policy.Version, RouteCompatible: mailprocessing.GmailRouteCompatible(p)}
	if !out.RouteCompatible {
		return out, nil
	}
	suffix := ""
	if lock {
		suffix = " FOR SHARE"
	}
	err := q.QueryRow(ctx, `SELECT version,enabled,organization_id,primary_evidence,secondary_evidence,terms_version,changed_at,expires_at,
 COALESCE(enabled AND policy_version=$2 AND primary_credential_id=$3 AND primary_credential_version=$4
  AND secondary_credential_id=$5 AND secondary_credential_version=$6 AND route_id=$7
  AND terms_version=$8 AND changed_by IS NOT NULL AND expires_at>clock_timestamp(),false)
 FROM gmail_ai_eligibility WHERE profile_id=$1`+suffix, p.ID, policy.Version, p.Primary.CredentialID, p.Primary.CredentialVersion,
		p.Secondary.CredentialID, p.Secondary.CredentialVersion, p.RouteProof.ID, mailprocessing.GmailTermsVersion).
		Scan(&out.Version, &out.Enabled, &out.OrganizationID, &out.PrimaryEvidence, &out.SecondaryEvidence, &out.TermsVersion, &out.ConfirmedAt, &out.ExpiresAt, &out.Eligible)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if !out.Enabled {
		out.ConfirmedAt = nil
	}
	out.Eligible = out.Eligible && policy.Enabled && policy.PrimaryConfirmed && policy.SecondaryConfirmed && mailprocessing.StandardProofCurrent(policy)
	return out, processingError(err)
}

func processingSourceBlockedReason(ctx context.Context, q runtimeQuery, owner, account, provider, host string, p airuntime.Profile, policy mailprocessing.Policy, lock bool) (string, error) {
	switch provider {
	case "gmail":
		proof, err := gmailEligibility(ctx, q, p, policy, lock)
		if err != nil || !proof.Eligible {
			return mailprocessing.GmailEligibilityRequired, err
		}
		current, err := gmailMCPAccountCurrent(ctx, q, owner, account, lock)
		if err != nil || !current {
			return "reauthorization_required", processingError(err)
		}
		return "", nil
	case "imap":
		if !mailprocessing.GoogleIMAPHost(host) {
			return "", nil
		}
	case "fastmail", "outlook", "franklymail":
		return "", nil
	}
	return mailprocessing.GmailEligibilityRequired, nil
}

func (r *MailProcessingRepository) ReadGmailEligibility(ctx context.Context, actor string) (mailprocessing.GmailEligibility, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return mailprocessing.GmailEligibility{}, processingError(err)
	}
	defer tx.Rollback(ctx)
	if err = runtimeAdmin(ctx, tx, actor, false); err != nil {
		return mailprocessing.GmailEligibility{}, processingError(err)
	}
	state, p, err := processingState(ctx, tx, false)
	if err != nil || state.Policy == nil {
		return mailprocessing.GmailEligibility{}, processingError(err)
	}
	out, err := gmailEligibility(ctx, tx, p, *state.Policy, false)
	if err == nil && out.Eligible {
		if readyErr := runtimeProfileReady(ctx, tx, p, true, false); readyErr != nil {
			if errors.Is(readyErr, airuntime.ErrUnavailable) {
				return mailprocessing.GmailEligibility{}, processingError(readyErr)
			}
			out.Eligible = false
		}
	}
	return out, err
}

func (r *MailProcessingRepository) SaveGmailEligibility(ctx context.Context, actor string, in mailprocessing.GmailEligibilityInput) (mailprocessing.GmailEligibility, error) {
	var out mailprocessing.GmailEligibility
	if !mailprocessing.ValidGmailEligibility(in, time.Now()) {
		return out, mailprocessing.ErrInvalid
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return out, processingError(err)
	}
	defer tx.Rollback(ctx)
	if err = runtimeAdmin(ctx, tx, actor, true); err != nil {
		return out, processingError(err)
	}
	state, p, err := processingState(ctx, tx, true)
	if err != nil {
		return out, err
	}
	if state.Policy == nil || p.ID != in.ProfileID || state.Policy.Version != in.PolicyVersion || !mailprocessing.GmailRouteCompatible(p) {
		return out, mailprocessing.ErrConflict
	}
	if in.Enabled {
		if !state.Policy.Enabled || !state.Policy.PrimaryConfirmed || !state.Policy.SecondaryConfirmed || !mailprocessing.StandardProofCurrent(*state.Policy) {
			return out, mailprocessing.ErrConflict
		}
		if err = runtimeProfileReady(ctx, tx, p, true, true); err != nil {
			return out, processingError(err)
		}
	}
	var version int64
	err = tx.QueryRow(ctx, `SELECT version FROM gmail_ai_eligibility WHERE profile_id=$1 FOR UPDATE`, p.ID).Scan(&version)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, processingError(err)
	}
	if version != in.ExpectedVersion {
		return out, mailprocessing.ErrConflict
	}
	var now time.Time
	if err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return out, processingError(err)
	}
	if !mailprocessing.ValidGmailEligibility(in, now) {
		return out, mailprocessing.ErrInvalid
	}
	res, err := tx.Exec(ctx, `INSERT INTO gmail_ai_eligibility(profile_id,policy_version,version,primary_credential_id,primary_credential_version,
 secondary_credential_id,secondary_credential_version,route_id,enabled,organization_id,primary_evidence,secondary_evidence,terms_version,changed_by,changed_at,expires_at)
 VALUES($1,$2,$3::bigint+1,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
 ON CONFLICT(profile_id) DO UPDATE SET version=excluded.version,policy_version=excluded.policy_version,enabled=excluded.enabled,
 organization_id=excluded.organization_id,primary_evidence=excluded.primary_evidence,secondary_evidence=excluded.secondary_evidence,
 terms_version=excluded.terms_version,changed_by=excluded.changed_by,changed_at=excluded.changed_at,expires_at=excluded.expires_at
 WHERE gmail_ai_eligibility.version=$3`, p.ID, in.PolicyVersion, in.ExpectedVersion, p.Primary.CredentialID, p.Primary.CredentialVersion,
		p.Secondary.CredentialID, p.Secondary.CredentialVersion, p.RouteProof.ID, in.Enabled, in.OrganizationID, in.PrimaryEvidence,
		in.SecondaryEvidence, mailprocessing.GmailTermsVersion, actor, now, in.ExpiresAt)
	if err != nil {
		return out, processingError(err)
	}
	if res.RowsAffected() != 1 {
		return out, mailprocessing.ErrConflict
	}
	if _, err = tx.Exec(ctx, `INSERT INTO gmail_ai_eligibility_audit(profile_id,version,enabled,actor_id) VALUES($1,$2,$3,$4)`, p.ID, version+1, in.Enabled, actor); err != nil {
		return out, processingError(err)
	}
	out, err = gmailEligibility(ctx, tx, p, *state.Policy, false)
	if err != nil {
		return out, err
	}
	return out, processingError(tx.Commit(ctx))
}
