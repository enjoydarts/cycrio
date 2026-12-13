package database

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/enjoydarts/cycrio/internal/diagnostics"

	"github.com/enjoydarts/cycrio/internal/subscriptions"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type SubscriptionRepository struct{ pool *pgxpool.Pool }

func NewSubscriptionRepository(pool *pgxpool.Pool) *SubscriptionRepository {
	return &SubscriptionRepository{pool}
}
func subscriptionError(e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, pgx.ErrNoRows) {
		return subscriptions.ErrNotFound
	}
	var p *pgconn.PgError
	if errors.As(e, &p) {
		switch p.Code {
		case "23505", "40001", "40P01":
			return subscriptions.ErrConflict
		case "23514":
			return subscriptions.ErrInvalid
		}
	}
	if errors.Is(e, subscriptions.ErrNotFound) || errors.Is(e, subscriptions.ErrConflict) || errors.Is(e, subscriptions.ErrInvalid) {
		return e
	}
	return diagnostics.Wrap(subscriptions.ErrUnavailable, e)
}
func (r *SubscriptionRepository) begin(ctx context.Context, owner string) (pgx.Tx, error) {
	if !subscriptions.ValidID(owner) {
		return nil, subscriptions.ErrInvalid
	}
	tx, e := r.pool.Begin(ctx)
	if e != nil {
		return nil, diagnostics.Wrap(subscriptions.ErrUnavailable, e)
	}
	var state string
	// Serialize owner mutations without conflicting with administrator audit FK checks.
	e = tx.QueryRow(ctx, `SELECT state FROM users WHERE id=$1 FOR NO KEY UPDATE`, owner).Scan(&state)
	if e != nil || state != "active" {
		tx.Rollback(ctx)
		if e == nil || errors.Is(e, pgx.ErrNoRows) {
			return nil, subscriptions.ErrNotFound
		}
		return nil, subscriptionError(e)
	}
	return tx, nil
}

const effectiveNextBilling = `subscription_effective_next_billing(subscriptions,(CURRENT_TIMESTAMP AT TIME ZONE 'Asia/Tokyo')::date)`
const subscriptionColumns = `id,version,service,plan,amount,currency,interval_unit,interval_count,to_char(` + effectiveNextBilling + `,'YYYY-MM-DD'),status,created_at,updated_at,provenance,contract_kind,to_char(effective_date,'YYYY-MM-DD'),to_char(access_end_date,'YYYY-MM-DD'),next_billing_mode,display_name,to_char(trial_end_date,'YYYY-MM-DD'),auto_renew,to_char(next_billing_date,'YYYY-MM-DD'),logo_domain`

func scanSubscription(row pgx.Row) (subscriptions.Subscription, error) {
	var s subscriptions.Subscription
	e := row.Scan(&s.ID, &s.Version, &s.Service, &s.Plan, &s.Amount, &s.Currency, &s.IntervalUnit, &s.IntervalCount, &s.NextBillingDate, &s.Status, &s.CreatedAt, &s.UpdatedAt, &s.Provenance, &s.ContractKind, &s.EffectiveDate, &s.AccessEndDate, &s.NextBillingMode, &s.DisplayName, &s.TrialEndDate, &s.AutoRenew, &s.ManualNextBillingDate, &s.LogoDomain)
	s.Sources = []subscriptions.Source{}
	return s, subscriptionError(e)
}
func fillSubscription(ctx context.Context, tx pgx.Tx, owner string, s *subscriptions.Subscription) error {
	rows, e := tx.Query(ctx, `SELECT s.result_id,s.event_index,i.events->s.event_index,s.provenance,a.id,a.label,a.provider,i.received_at,s.affects_billing_anchor
	 FROM subscription_sources s
	 JOIN mail_processing_items i ON i.owner_id=s.owner_id AND i.id=s.result_id
	 LEFT JOIN mail_processing_runs r ON r.owner_id=i.owner_id AND r.account_id=i.account_id AND r.id=i.run_id
	 LEFT JOIN mail_accounts a ON a.owner_id=r.owner_id AND a.id=r.account_id
	 WHERE s.owner_id=$1 AND s.subscription_id=$2 ORDER BY s.created_at,s.result_id,s.event_index`, owner, s.ID)
	if e != nil {
		return subscriptionError(e)
	}
	defer rows.Close()
	for rows.Next() {
		var source subscriptions.Source
		var raw []byte
		if e = rows.Scan(&source.ResultID, &source.EventIndex, &raw, &source.Provenance, &source.AccountID, &source.AccountLabel, &source.Provider, &source.ReceivedAt, &source.AffectsBillingAnchor); e != nil {
			return subscriptionError(e)
		}
		if e := json.Unmarshal(raw, &source.OriginalEvent); e != nil {
			return diagnostics.Wrap(subscriptions.ErrUnavailable, e)
		}
		s.Sources = append(s.Sources, source)
	}
	return subscriptionError(rows.Err())
}
func (r *SubscriptionRepository) Get(ctx context.Context, owner, id string) (subscriptions.Subscription, error) {
	if !subscriptions.ValidID(id) {
		return subscriptions.Subscription{}, subscriptions.ErrInvalid
	}
	tx, e := r.begin(ctx, owner)
	if e != nil {
		return subscriptions.Subscription{}, e
	}
	defer tx.Rollback(ctx)
	s, e := scanSubscription(tx.QueryRow(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE owner_id=$1 AND id=$2 AND deleted_at IS NULL`, owner, id))
	if e == nil {
		e = fillSubscription(ctx, tx, owner, &s)
	}
	return s, e
}
func validateCandidateSource(ctx context.Context, tx pgx.Tx, owner, result string, index int) error {
	reserved, reservationErr := reservedScheduledSource(ctx, tx, owner, result, index)
	if reservationErr != nil {
		return reservationErr
	}
	if reserved {
		return subscriptions.ErrConflict
	}
	var protected bool
	if e := tx.QueryRow(ctx, `SELECT `+reanalysisPriorDecision+` FROM mail_processing_items i WHERE i.owner_id=$1 AND i.id=$2`, owner, result).Scan(&protected); e != nil {
		return subscriptionError(e)
	}
	if protected {
		return subscriptions.ErrConflict
	}
	var state, sourceAccount, sourceProvider, sourceState string
	var count int
	e := tx.QueryRow(ctx, `SELECT i.state,jsonb_array_length(i.events),i.account_id,source_account.provider,source_account.state FROM mail_processing_items i
 JOIN mail_accounts source_account ON source_account.owner_id=i.owner_id AND source_account.id=i.account_id
 WHERE i.owner_id=$1 AND i.id=$2 FOR SHARE OF i`, owner, result).Scan(&state, &count, &sourceAccount, &sourceProvider, &sourceState)
	if e != nil {
		return subscriptionError(e)
	}
	if sourceProvider == "gmail" {
		if sourceState != "ready" {
			return subscriptions.ErrConflict
		}
		current, err := gmailMCPAccountCurrent(ctx, tx, owner, sourceAccount, true)
		if err != nil {
			return subscriptionError(err)
		}
		if !current {
			return subscriptions.ErrConflict
		}
	}
	if state != "succeeded" || index < 0 || index >= count {
		return subscriptions.ErrInvalid
	}
	var current bool
	if e = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM mail_processing_items newer WHERE newer.owner_id=i.owner_id AND newer.message_id=i.message_id AND newer.state IN ('succeeded','not_related') AND (newer.created_at,newer.id)>(i.created_at,i.id)) FROM mail_processing_items i WHERE i.owner_id=$1 AND i.id=$2`, owner, result).Scan(&current); e != nil {
		return subscriptionError(e)
	}
	if !current {
		return subscriptions.ErrConflict
	}
	return nil
}
func sourceSubscription(ctx context.Context, tx pgx.Tx, owner, id, result string, index int) error {
	if e := validateCandidateSource(ctx, tx, owner, result, index); e != nil {
		return e
	}
	var dismissed bool
	if e := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM subscription_candidate_dismissals d JOIN mail_processing_items i ON i.owner_id=d.owner_id AND i.id=d.result_id WHERE d.owner_id=$1 AND d.result_id=$2 AND i.events->d.event_index=i.events->$3::integer)
 OR EXISTS(SELECT 1 FROM subscription_sources s JOIN mail_processing_items i ON i.owner_id=s.owner_id AND i.id=s.result_id WHERE s.owner_id=$1 AND s.result_id=$2 AND i.events->s.event_index=i.events->$3::integer)`, owner, result, index).Scan(&dismissed); e != nil {
		return subscriptionError(e)
	}
	if dismissed {
		return subscriptions.ErrConflict
	}
	_, e := tx.Exec(ctx, `INSERT INTO subscription_sources(owner_id,subscription_id,result_id,event_index) VALUES($1,$2,$3,$4)`, owner, id, result, index)
	return subscriptionError(e)
}
func completeSubscription(ctx context.Context, tx pgx.Tx, owner, id, action string) (subscriptions.Subscription, error) {
	s, e := scanSubscription(tx.QueryRow(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE owner_id=$1 AND id=$2`, owner, id))
	if e != nil {
		return s, e
	}
	if e = fillSubscription(ctx, tx, owner, &s); e != nil {
		return subscriptions.Subscription{}, e
	}
	if _, e = tx.Exec(ctx, `INSERT INTO subscription_audit(id,owner_id,actor_id,subscription_id,version,action) VALUES($1,$2,$2,$3,$4,$5)`, uuid.NewString(), owner, id, s.Version, action); e != nil {
		return subscriptions.Subscription{}, subscriptionError(e)
	}
	if e = tx.Commit(ctx); e != nil {
		return subscriptions.Subscription{}, subscriptionError(e)
	}
	return s, nil
}
func (r *SubscriptionRepository) Create(ctx context.Context, owner string, in subscriptions.CreateInput) (subscriptions.Subscription, error) {
	// Compare the complete submitted document before trimming editable labels.
	raw, _ := json.Marshal(in)
	in, e := subscriptions.NormalizeCreate(in)
	if e != nil {
		return subscriptions.Subscription{}, e
	}
	tx, e := r.begin(ctx, owner)
	if e != nil {
		return subscriptions.Subscription{}, e
	}
	defer tx.Rollback(ctx)
	var existing string
	var same bool
	e = tx.QueryRow(ctx, `SELECT id,('{"trial_end_date":null,"auto_renew":null,"logo_domain":null}'::jsonb||request_doc)=('{"trial_end_date":null,"auto_renew":null,"logo_domain":null}'::jsonb||$3::jsonb) FROM subscriptions WHERE owner_id=$1 AND request_id=$2`, owner, in.RequestID, raw).Scan(&existing, &same)
	if e == nil {
		if !same {
			return subscriptions.Subscription{}, subscriptions.ErrConflict
		}
		s, e := scanSubscription(tx.QueryRow(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE owner_id=$1 AND id=$2 AND deleted_at IS NULL`, owner, existing))
		if e == nil {
			e = fillSubscription(ctx, tx, owner, &s)
		}
		return s, e
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return subscriptions.Subscription{}, subscriptionError(e)
	}
	id := uuid.NewString()
	_, e = tx.Exec(ctx, `INSERT INTO subscriptions(id,owner_id,request_id,request_doc,service,plan,amount,currency,interval_unit,interval_count,next_billing_date,status,contract_kind,effective_date,access_end_date,next_billing_mode,trial_end_date,auto_renew,logo_domain) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::text::date,$12,$13,$14::text::date,$15::text::date,$16,$17::text::date,$18,$19)`, id, owner, in.RequestID, raw, in.Service, in.Plan, in.Amount, in.Currency, in.IntervalUnit, in.IntervalCount, in.NextBillingDate, in.Status, in.ContractKind, in.EffectiveDate, in.AccessEndDate, in.NextBillingMode, in.TrialEndDate, in.AutoRenew, in.LogoDomain)
	if e != nil {
		return subscriptions.Subscription{}, subscriptionError(e)
	}
	if in.SourceResultID != nil {
		if e = sourceSubscription(ctx, tx, owner, id, *in.SourceResultID, *in.SourceEventIndex); e != nil {
			return subscriptions.Subscription{}, e
		}
	}
	for _, source := range in.AdditionalSources {
		if e = sourceSubscription(ctx, tx, owner, id, source.ResultID, source.EventIndex); e != nil {
			return subscriptions.Subscription{}, e
		}
	}
	return completeSubscription(ctx, tx, owner, id, "created")
}
func lockSubscription(ctx context.Context, tx pgx.Tx, owner, id string, expected int64) error {
	var version int64
	e := tx.QueryRow(ctx, `SELECT version FROM subscriptions WHERE owner_id=$1 AND id=$2 AND deleted_at IS NULL FOR UPDATE`, owner, id).Scan(&version)
	if e != nil {
		return subscriptionError(e)
	}
	if version != expected {
		return subscriptions.ErrConflict
	}
	return nil
}
func (r *SubscriptionRepository) Update(ctx context.Context, owner, id string, in subscriptions.UpdateInput) (subscriptions.Subscription, error) {
	if !subscriptions.ValidID(id) {
		return subscriptions.Subscription{}, subscriptions.ErrInvalid
	}
	in, e := subscriptions.NormalizeUpdate(in)
	if e != nil {
		return subscriptions.Subscription{}, e
	}
	tx, e := r.begin(ctx, owner)
	if e != nil {
		return subscriptions.Subscription{}, e
	}
	defer tx.Rollback(ctx)
	if e = lockSubscription(ctx, tx, owner, id, in.ExpectedVersion); e != nil {
		return subscriptions.Subscription{}, e
	}
	prior, e := scanSubscription(tx.QueryRow(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE owner_id=$1 AND id=$2 AND deleted_at IS NULL`, owner, id))
	if e != nil {
		return subscriptions.Subscription{}, e
	}
	// The API date is a projection in automatic mode. Never save a calculated
	// response date over the independently retained manual value.
	var priorMode string
	var priorKind string
	var manualDate *string
	if e = tx.QueryRow(ctx, `SELECT next_billing_mode,to_char(next_billing_date,'YYYY-MM-DD'),contract_kind FROM subscriptions WHERE owner_id=$1 AND id=$2`, owner, id).Scan(&priorMode, &manualDate, &priorKind); e != nil {
		return subscriptions.Subscription{}, subscriptionError(e)
	}
	if in.NextBillingMode == "" {
		in.NextBillingMode = priorMode
	}
	if in.NextBillingMode == "automatic" {
		in.NextBillingDate = manualDate
	}
	// Legacy editors submit the effective projection. A suppressed null is not
	// consent to erase the independently stored manual date. New editors use the
	// raw DTO and mark explicit clears; non-null legacy edits remain compatible.
	if in.NextBillingMode == "manual" && priorMode == "manual" && in.NextBillingDate == nil && !in.NextBillingDateExplicit && prior.NextBillingDate == nil {
		in.NextBillingDate = manualDate
	}
	// Explicitly converting the contract to fixed-term removes recurring facts;
	// a historical manual billing date cannot remain attached to that lifecycle.
	if !in.PreserveLifecycle && in.ContractKind == "fixed_term" && priorKind != "fixed_term" {
		in.NextBillingDate = nil
		in.NextBillingMode = "manual"
	}
	if in.PreserveLifecycle {
		in.ContractKind, in.EffectiveDate, in.AccessEndDate = prior.ContractKind, prior.EffectiveDate, prior.AccessEndDate
	}
	if in.PreserveTrialEndDate {
		in.TrialEndDate = prior.TrialEndDate
	}
	if in.PreserveAutoRenew {
		in.AutoRenew = prior.AutoRenew
	}
	if !in.LogoDomainExplicit {
		in.LogoDomain = prior.LogoDomain
	}
	in.Values, e = subscriptions.Normalize(in.Values)
	if e != nil {
		return subscriptions.Subscription{}, e
	}
	changedSchedule, e := invalidateSchedule(ctx, tx, owner, id, in)
	if e != nil {
		return subscriptions.Subscription{}, e
	}
	_, e = tx.Exec(ctx, `UPDATE subscriptions SET provenance='owner_confirmed',version=version+1,service=$3,plan=$4,amount=$5,currency=$6,interval_unit=$7,interval_count=$8,next_billing_date=$9::text::date,status=$10,contract_kind=$11,effective_date=$12::text::date,access_end_date=$13::text::date,next_billing_mode=$14,trial_end_date=$15::text::date,auto_renew=$16,logo_domain=$17,updated_at=clock_timestamp() WHERE owner_id=$1 AND id=$2`, owner, id, in.Service, in.Plan, in.Amount, in.Currency, in.IntervalUnit, in.IntervalCount, in.NextBillingDate, in.Status, in.ContractKind, in.EffectiveDate, in.AccessEndDate, in.NextBillingMode, in.TrialEndDate, in.AutoRenew, in.LogoDomain)
	if e != nil {
		return subscriptions.Subscription{}, subscriptionError(e)
	}
	if changedSchedule {
		if e = auditSchedule(ctx, tx, owner, id, "legacy_updated", nil); e != nil {
			return subscriptions.Subscription{}, e
		}
	}
	return completeSubscription(ctx, tx, owner, id, "updated")
}
func (r *SubscriptionRepository) AttachSource(ctx context.Context, owner, id string, in subscriptions.SourceInput) (subscriptions.Subscription, error) {
	if !subscriptions.ValidID(id) || !subscriptions.ValidSourceInput(in) {
		return subscriptions.Subscription{}, subscriptions.ErrInvalid
	}
	tx, e := r.begin(ctx, owner)
	if e != nil {
		return subscriptions.Subscription{}, e
	}
	defer tx.Rollback(ctx)
	refs := append([]subscriptions.CandidateSourceRef{{ResultID: in.SourceResultID, EventIndex: in.SourceEventIndex}}, in.AdditionalSources...)
	missing := []subscriptions.CandidateSourceRef{}
	for _, ref := range refs {
		var attached string
		e = tx.QueryRow(ctx, `SELECT subscription_id FROM subscription_sources WHERE owner_id=$1 AND result_id=$2 AND event_index=$3`, owner, ref.ResultID, ref.EventIndex).Scan(&attached)
		if errors.Is(e, pgx.ErrNoRows) {
			missing = append(missing, ref)
			continue
		}
		if e != nil {
			return subscriptions.Subscription{}, subscriptionError(e)
		}
		if attached != id {
			return subscriptions.Subscription{}, subscriptions.ErrConflict
		}
	}
	if len(missing) == 0 {
		s, e := scanSubscription(tx.QueryRow(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE owner_id=$1 AND id=$2 AND deleted_at IS NULL`, owner, id))
		if e == nil {
			e = fillSubscription(ctx, tx, owner, &s)
		}
		return s, e
	}
	if e = lockSubscription(ctx, tx, owner, id, in.ExpectedVersion); e != nil {
		return subscriptions.Subscription{}, e
	}
	for _, ref := range missing {
		if e = sourceSubscription(ctx, tx, owner, id, ref.ResultID, ref.EventIndex); e != nil {
			return subscriptions.Subscription{}, e
		}
		if _, e = tx.Exec(ctx, `UPDATE subscription_sources SET affects_billing_anchor=false WHERE owner_id=$1 AND result_id=$2 AND event_index=$3`, owner, ref.ResultID, ref.EventIndex); e != nil {
			return subscriptions.Subscription{}, subscriptionError(e)
		}
	}
	if _, e = tx.Exec(ctx, `UPDATE subscriptions SET version=version+1,updated_at=clock_timestamp() WHERE owner_id=$1 AND id=$2`, owner, id); e != nil {
		return subscriptions.Subscription{}, subscriptionError(e)
	}
	return completeSubscription(ctx, tx, owner, id, "source_attached")
}
