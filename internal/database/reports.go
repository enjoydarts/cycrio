package database

import (
	"context"
	"errors"
	"github.com/enjoydarts/cycrio/internal/diagnostics"
	"time"

	"github.com/enjoydarts/cycrio/internal/reports"
	"github.com/enjoydarts/cycrio/internal/subscriptions"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ReportsRepository struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

func NewReportsRepository(pool *pgxpool.Pool, now ...func() time.Time) *ReportsRepository {
	clock := time.Now
	if len(now) > 0 && now[0] != nil {
		clock = now[0]
	}
	return &ReportsRepository{pool: pool, now: clock}
}

func (r *ReportsRepository) Read(ctx context.Context, owner, month string) (reports.Report, error) {
	var out reports.Report
	now := r.now()
	start, end, err := reports.Period(now, month)
	if err != nil {
		return out, err
	}
	tx, err := r.beginRead(ctx, owner)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	contracts, err := readReportContracts(ctx, tx, owner, now)
	if err != nil {
		return out, err
	}
	records := []reports.Record{}
	rows, err := tx.Query(ctx, `SELECT s.id,s.service,s.plan,to_char(b.occurred_on,'YYYY-MM'),b.currency,b.kind,sum(b.amount::numeric)::text,count(*),s.display_name
 FROM billing_events b JOIN subscriptions s ON s.id=b.subscription_id AND s.owner_id=b.owner_id
 WHERE b.owner_id=$1 AND s.owner_id=$1 AND s.deleted_at IS NULL AND b.state='active' AND b.occurred_on>=$2::date AND b.occurred_on<$3::date
 GROUP BY s.id,s.service,s.plan,s.display_name,to_char(b.occurred_on,'YYYY-MM'),b.currency,b.kind
 ORDER BY to_char(b.occurred_on,'YYYY-MM'),s.service,s.id,b.currency,b.kind`, owner, start.Format("2006-01-02"), end.Format("2006-01-02"))
	if err != nil {
		return out, diagnostics.Wrap(reports.ErrUnavailable, err)
	}
	for rows.Next() {
		var record reports.Record
		if diagnosticErr := rows.Scan(&record.SubscriptionID, &record.Service, &record.Plan, &record.Month, &record.Currency, &record.Kind, &record.Amount, &record.Count, &record.DisplayName); diagnosticErr != nil {
			rows.Close()
			return out, diagnostics.Wrap(reports.ErrUnavailable, diagnosticErr)
		}
		records = append(records, record)
	}
	rows.Close()
	if diagnosticErr := rows.Err(); diagnosticErr != nil {
		return out, diagnostics.Wrap(reports.ErrUnavailable, diagnosticErr)
	}
	out, err = reports.Build(now, month, contracts, records)
	if err != nil {
		return reports.Report{}, err
	}
	if diagnosticErr := tx.Commit(ctx); diagnosticErr != nil {
		return reports.Report{}, diagnostics.Wrap(reports.ErrUnavailable, diagnosticErr)
	}
	return out, nil
}

func (r *ReportsRepository) Upcoming(ctx context.Context, owner string, days int) (reports.UpcomingPayments, error) {
	if days < 1 || days > reports.MaxUpcomingDays {
		return reports.UpcomingPayments{}, reports.ErrInvalid
	}
	now := r.now()
	tx, err := r.beginRead(ctx, owner)
	if err != nil {
		return reports.UpcomingPayments{}, err
	}
	defer tx.Rollback(ctx)
	contracts, err := readReportContracts(ctx, tx, owner, now)
	if err != nil {
		return reports.UpcomingPayments{}, err
	}
	out, err := reports.BuildUpcomingPayments(now, days, contracts)
	if err != nil {
		return reports.UpcomingPayments{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return reports.UpcomingPayments{}, diagnostics.Wrap(reports.ErrUnavailable, err)
	}
	return out, nil
}

func (r *ReportsRepository) beginRead(ctx context.Context, owner string) (pgx.Tx, error) {
	if !subscriptions.ValidID(owner) {
		return nil, reports.ErrInvalid
	}
	// This reference-only transaction uses the same owner lock as overview. A
	// PostgreSQL READ ONLY transaction cannot take the required FOR SHARE lock.
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, diagnostics.Wrap(reports.ErrUnavailable, err)
	}
	var state string
	err = tx.QueryRow(ctx, `SELECT state FROM users WHERE id=$1 FOR SHARE`, owner).Scan(&state)
	if err != nil || state != "active" {
		_ = tx.Rollback(ctx)
		if errors.Is(err, pgx.ErrNoRows) || err == nil {
			return nil, reports.ErrNotFound
		}
		return nil, diagnostics.Wrap(reports.ErrUnavailable, err)
	}
	return tx, nil
}

func readReportContracts(ctx context.Context, tx pgx.Tx, owner string, now time.Time) ([]reports.Contract, error) {
	contracts := []reports.Contract{}
	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	rows, err := tx.Query(ctx, `SELECT id,service,plan,status,contract_kind,amount,currency,interval_unit,interval_count,to_char(subscription_effective_next_billing(subscriptions,$2::date),'YYYY-MM-DD'),next_billing_mode,display_name,to_char(access_end_date,'YYYY-MM-DD'),to_char(trial_end_date,'YYYY-MM-DD'),auto_renew,subscription_billing_suppression_reason(subscriptions,$2::date) IS NOT NULL FROM subscriptions WHERE owner_id=$1 AND deleted_at IS NULL ORDER BY service,id`, owner, now.In(jst).Format("2006-01-02"))
	if err != nil {
		return nil, diagnostics.Wrap(reports.ErrUnavailable, err)
	}
	defer rows.Close()
	for rows.Next() {
		var c reports.Contract
		if diagnosticErr := rows.Scan(&c.ID, &c.Service, &c.Plan, &c.Status, &c.ContractKind, &c.Amount, &c.Currency, &c.IntervalUnit, &c.IntervalCount, &c.NextBillingDate, &c.NextBillingMode, &c.DisplayName, &c.AccessEndDate, &c.TrialEndDate, &c.AutoRenew, &c.BillingDateSuppressed); diagnosticErr != nil {
			return nil, diagnostics.Wrap(reports.ErrUnavailable, diagnosticErr)
		}
		contracts = append(contracts, c)
	}
	if diagnosticErr := rows.Err(); diagnosticErr != nil {
		return nil, diagnostics.Wrap(reports.ErrUnavailable, diagnosticErr)
	}
	return contracts, nil
}
