package database

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/enjoydarts/cycrio/internal/ai"
	"github.com/enjoydarts/cycrio/internal/airuntime"
	"github.com/enjoydarts/cycrio/internal/diagnostics"
	"github.com/enjoydarts/cycrio/internal/mailprocessing"
	"github.com/enjoydarts/cycrio/internal/subscriptionprompts"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"time"
)

type MailProcessingRepository struct{ pool *pgxpool.Pool }

var _ mailprocessing.Repository = (*MailProcessingRepository)(nil)

func NewMailProcessingRepository(p *pgxpool.Pool) *MailProcessingRepository {
	return &MailProcessingRepository{p}
}
func processingError(e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, pgx.ErrNoRows) || errors.Is(e, airuntime.ErrNotFound) || errors.Is(e, mailprocessing.ErrNotFound) {
		return mailprocessing.ErrNotFound
	}
	var pg *pgconn.PgError
	if errors.Is(e, airuntime.ErrConflict) || errors.Is(e, airuntime.ErrCredentialsRequired) || errors.Is(e, mailprocessing.ErrConflict) || errors.As(e, &pg) && pg.Code == "23505" {
		return mailprocessing.ErrConflict
	}
	if errors.Is(e, airuntime.ErrInvalid) || errors.Is(e, mailprocessing.ErrInvalid) {
		return mailprocessing.ErrInvalid
	}
	return diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
}

const processingRunColumns = `id,account_id,state,max_messages,total_count,completed_count,related_count,unrelated_count,failed_count,unknown_count,created_at,started_at,finished_at`

func scanProcessingRun(row pgx.Row) (mailprocessing.Run, error) {
	var r mailprocessing.Run
	e := row.Scan(&r.ID, &r.AccountID, &r.State, &r.MaxMessages, &r.TotalCount, &r.CompletedCount, &r.RelatedCount, &r.UnrelatedCount, &r.FailedCount, &r.UnknownCount, &r.CreatedAt, &r.StartedAt, &r.FinishedAt)
	return r, processingError(e)
}
func (r *MailProcessingRepository) beginAccount(ctx context.Context, owner, account string) (pgx.Tx, error) {
	if !mailprocessing.ValidID(owner) || !mailprocessing.ValidID(account) {
		return nil, mailprocessing.ErrInvalid
	}
	tx, e := r.pool.Begin(ctx)
	if e != nil {
		return nil, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	var state string
	// State updates must serialize with processing, while admin audit FK
	// checks may take KEY SHARE on this same actor after provider/model locks.
	e = tx.QueryRow(ctx, `SELECT state FROM users WHERE id=$1 FOR NO KEY UPDATE`, owner).Scan(&state)
	if e != nil || state != "active" {
		tx.Rollback(ctx)
		if e == nil || errors.Is(e, pgx.ErrNoRows) {
			return nil, mailprocessing.ErrNotFound
		}
		return nil, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	var found string
	// Provider call attribution takes KEY SHARE after model references. The
	// account identity stays fixed; ordinary account edits still serialize.
	if e = tx.QueryRow(ctx, `SELECT id FROM mail_accounts WHERE id=$1 AND owner_id=$2 FOR NO KEY UPDATE`, account, owner).Scan(&found); e != nil {
		tx.Rollback(ctx)
		return nil, processingError(e)
	}
	return tx, nil
}

// A pending message has no submitted/finished attempt. Cancelled, unsent
// snapshots alone do not consume it; failed and unknown attempts always do.
const processingPending = `NOT EXISTS(SELECT 1 FROM mail_processing_items i WHERE i.message_id=m.id AND i.state<>'cancelled')`

// API identities can belong to multiple labels. Eligibility follows a folder
// in which this specific message was discovered, while retaining its original
// immutable source folder for decryption. An unrelated selected folder never
// grants access to a remote reference.
const processingSourceSelected = `((m.remote_fingerprint IS NULL AND coalesce(f.selected AND f.available AND f.selectable,false)) OR (m.remote_fingerprint IS NOT NULL AND EXISTS(SELECT 1 FROM mail_message_folder_memberships source_membership JOIN mail_account_folders selected_folder ON selected_folder.id=source_membership.folder_id AND selected_folder.account_id=source_membership.account_id WHERE source_membership.owner_id=m.owner_id AND source_membership.account_id=m.account_id AND source_membership.message_id=m.id AND selected_folder.selected AND selected_folder.available AND selected_folder.selectable)))`

const processingHistoricalDecision = `EXISTS(SELECT 1 FROM mail_processing_items old WHERE old.owner_id=m.owner_id AND old.message_id=m.id AND (EXISTS(SELECT 1 FROM subscription_sources s WHERE s.owner_id=old.owner_id AND s.result_id=old.id) OR EXISTS(SELECT 1 FROM subscription_candidate_dismissals d WHERE d.owner_id=old.owner_id AND d.result_id=old.id) OR EXISTS(SELECT 1 FROM subscription_scheduled_change_sources reserved WHERE reserved.owner_id=old.owner_id AND reserved.result_id=old.id)))`

// Only reanalysis results suppress events based on earlier message-level decisions.
// Ordinary extraction continues to honor its independent event decisions.
const reanalysisPriorDecision = `EXISTS(SELECT 1 FROM mail_processing_runs run WHERE run.id=i.run_id AND run.request_doc->>'reanalysis'='true') AND EXISTS(SELECT 1 FROM mail_processing_items old WHERE old.owner_id=i.owner_id AND old.message_id=i.message_id AND old.id<>i.id AND (EXISTS(SELECT 1 FROM subscription_sources s WHERE s.owner_id=old.owner_id AND s.result_id=old.id) OR EXISTS(SELECT 1 FROM subscription_candidate_dismissals d WHERE d.owner_id=old.owner_id AND d.result_id=old.id) OR EXISTS(SELECT 1 FROM subscription_scheduled_change_sources reserved WHERE reserved.owner_id=old.owner_id AND reserved.result_id=old.id)))`

func processingPreview(ctx context.Context, tx pgx.Tx, owner, account string, lock bool) (mailprocessing.Preview, error) {
	out := mailprocessing.Preview{AccountID: account}
	var state, provider, host string
	if e := tx.QueryRow(ctx, `SELECT version,state,provider,host FROM mail_accounts WHERE id=$1 AND owner_id=$2`, account, owner).Scan(&out.ExpectedVersion, &state, &provider, &host); e != nil {
		return out, processingError(e)
	}
	settings, p, e := processingState(ctx, tx, lock)
	if e != nil {
		return out, e
	}
	out.RuntimeVersion = settings.RuntimeVersion
	if settings.Profile != nil {
		public := settings.Profile
		out.ProfileID = &public.ID
		out.Primary = &public.Primary
		out.Secondary = &public.Secondary
		out.PolicyVersion = settings.Policy.Version
		out.FullEmailAllowed = settings.Policy.FullEmailAllowed
		out.MaxInputBytes = public.MaxInputBytes
		out.MaxOutputTokens = public.MaxOutputTokens
		out.TimeoutSeconds = public.TimeoutSeconds
	}
	if e = tx.QueryRow(ctx, `SELECT count(*) FROM mail_discovered_messages m LEFT JOIN mail_account_folders f ON f.id=m.folder_id AND f.account_id=m.account_id WHERE m.owner_id=$1 AND m.account_id=$2 AND `+processingSourceSelected+` AND `+processingPending, owner, account).Scan(&out.PendingCount); e != nil {
		return out, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	if e = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE state='failed'),count(*) FILTER(WHERE state='unknown') FROM (SELECT DISTINCT ON(message_id) message_id,state FROM mail_processing_items WHERE owner_id=$1 AND account_id=$2 AND state IN ('succeeded','not_related','failed','unknown') ORDER BY message_id,created_at DESC,id DESC) latest`, owner, account).Scan(&out.FailedCount, &out.UnknownCount); e != nil {
		return out, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	var active, folders, credential bool
	if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM mail_processing_runs WHERE account_id=$1 AND state IN ('queued','leased','running')),EXISTS(SELECT 1 FROM mail_account_folders WHERE account_id=$1 AND selected AND available AND selectable),EXISTS(SELECT 1 FROM mail_accounts a JOIN mail_account_credentials c ON c.account_id=a.id AND c.version=a.credential_version WHERE a.id=$1 AND c.state='active')`, account).Scan(&active, &folders, &credential); e != nil {
		return out, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	switch {
	case state != "ready":
		out.BlockedReason = "account_not_ready"
	case !credential:
		out.BlockedReason = "credentials_required"
	case !folders:
		out.BlockedReason = "folders_required"
	case settings.Profile == nil:
		out.BlockedReason = "runtime_inactive"
	case !settings.Policy.Enabled:
		out.BlockedReason = "policy_disabled"
	case !mailprocessing.StandardProofCurrent(*settings.Policy):
		out.BlockedReason = "policy_reconfirmation_required"
	case active:
		out.BlockedReason = "processing_active"
	default:
		if e = runtimeProfileReady(ctx, tx, p, true, lock); e != nil {
			out.BlockedReason = "configuration_unavailable"
		} else {
			reason, err := processingSourceBlockedReason(ctx, tx, owner, account, provider, host, p, *settings.Policy, lock)
			if err != nil {
				return out, err
			}
			if reason != "" {
				out.BlockedReason = reason
				return out, nil
			}
			if hold, err := typeSafeHold(ctx, tx, p); err != nil || hold != "" {
				out.BlockedReason = hold
				return out, err
			}
			budget, err := readAIBudget(ctx, tx, owner, time.Now())
			if err != nil {
				return out, processingError(err)
			}
			if budget.BlockedReason != "budget_pending" {
				out.BlockedReason = budget.BlockedReason
			}
			out.Ready = out.BlockedReason == ""
		}
	}
	return out, nil
}
func (r *MailProcessingRepository) Preview(ctx context.Context, owner, account string) (mailprocessing.Preview, error) {
	tx, e := r.beginAccount(ctx, owner, account)
	if e != nil {
		return mailprocessing.Preview{}, e
	}
	defer tx.Rollback(ctx)
	return processingPreview(ctx, tx, owner, account, false)
}

type processingRequest struct {
	Reanalysis       bool                 `json:"reanalysis,omitempty"`
	Before           string               `json:"before,omitempty"`
	PromptVersion    string               `json:"prompt_version,omitempty"`
	RetryAll         bool                 `json:"retry_all,omitempty"`
	Input            mailprocessing.Input `json:"input"`
	MessageID        string               `json:"message_id"`
	ExpectedResultID string               `json:"expected_result_id"`
	ConfirmUnknown   bool                 `json:"confirm_unknown"`
}

func (r *MailProcessingRepository) Request(ctx context.Context, owner, account string, in mailprocessing.Input) (mailprocessing.Run, error) {
	return r.request(ctx, owner, account, processingRequest{Input: in})
}
func (r *MailProcessingRepository) Retry(ctx context.Context, owner, account, message string, in mailprocessing.RetryInput) (mailprocessing.Run, error) {
	if !mailprocessing.ValidID(message) || !mailprocessing.ValidRetry(in) {
		return mailprocessing.Run{}, mailprocessing.ErrInvalid
	}
	return r.request(ctx, owner, account, processingRequest{Input: in.Input, MessageID: message, ExpectedResultID: in.ExpectedResultID, ConfirmUnknown: in.ConfirmUnknown})
}
func (r *MailProcessingRepository) RetryFailed(ctx context.Context, owner, account string, in mailprocessing.Input) (mailprocessing.RetryBatch, error) {
	return r.retryBatch(ctx, owner, account, processingRequest{Input: in, RetryAll: true})
}
func (r *MailProcessingRepository) Reanalyze(ctx context.Context, owner, account string, in mailprocessing.ReanalysisInput) (mailprocessing.RetryBatch, error) {
	if !mailprocessing.ValidReanalysis(in) {
		return mailprocessing.RetryBatch{}, mailprocessing.ErrInvalid
	}
	return r.retryBatch(ctx, owner, account, processingRequest{Input: in.Input, Reanalysis: true, Before: in.Before, PromptVersion: subscriptionprompts.Version})
}
func (r *MailProcessingRepository) retryBatch(ctx context.Context, owner, account string, request processingRequest) (mailprocessing.RetryBatch, error) {
	in := request.Input
	var out mailprocessing.RetryBatch
	if _, e := r.request(ctx, owner, account, request); e != nil {
		return out, e
	}
	var raw []byte
	if e := r.pool.QueryRow(ctx, `SELECT response_doc FROM mail_processing_retry_batches WHERE owner_id=$1 AND account_id=$2 AND request_id=$3`, owner, account, in.RequestID).Scan(&raw); e != nil {
		return out, processingError(e)
	}
	if diagnosticErr := json.Unmarshal(raw, &out); diagnosticErr != nil {
		return out, diagnostics.Wrap(mailprocessing.ErrUnavailable, diagnosticErr)
	}
	return out, nil
}
func (r *MailProcessingRepository) request(ctx context.Context, owner, account string, request processingRequest) (mailprocessing.Run, error) {
	in := request.Input
	if !mailprocessing.ValidInput(in) {
		return mailprocessing.Run{}, mailprocessing.ErrInvalid
	}
	if in.HistoryID != "" && (!request.RetryAll || len(in.HistoryID) > 200) {
		return mailprocessing.Run{}, mailprocessing.ErrInvalid
	}
	tx, e := r.beginAccount(ctx, owner, account)
	if e != nil {
		return mailprocessing.Run{}, e
	}
	defer tx.Rollback(ctx)
	raw, _ := json.Marshal(request)
	existing, e := scanProcessingRun(tx.QueryRow(ctx, `SELECT `+processingRunColumns+` FROM mail_processing_runs WHERE owner_id=$1 AND request_id=$2`, owner, in.RequestID))
	if e == nil {
		var same bool
		// Prompt identity belongs to the deployment, not the client's idempotency
		// document. Replay its frozen receipt even when new code has a new prompt.
		if e = tx.QueryRow(ctx, `SELECT account_id=$2 AND CASE WHEN $4 THEN request_doc-'prompt_version'=$3::jsonb-'prompt_version' ELSE request_doc=$3::jsonb END FROM mail_processing_runs WHERE id=$1`, existing.ID, account, raw, request.Reanalysis).Scan(&same); e != nil {
			return mailprocessing.Run{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
		}
		if !same {
			return mailprocessing.Run{}, mailprocessing.ErrConflict
		}
		return existing, nil
	}
	if !errors.Is(e, mailprocessing.ErrNotFound) {
		return mailprocessing.Run{}, e
	}
	if in.HistoryID != "" {
		var exists bool
		if e = tx.QueryRow(ctx, importHistoryCTE+`SELECT EXISTS(SELECT 1 FROM histories WHERE id=$3)`, owner, account, in.HistoryID).Scan(&exists); e != nil {
			return mailprocessing.Run{}, processingError(e)
		}
		if !exists {
			return mailprocessing.Run{}, mailprocessing.ErrNotFound
		}
	}
	p, e := processingPreview(ctx, tx, owner, account, true)
	if e != nil {
		return mailprocessing.Run{}, e
	}
	if !p.Ready || in.FullEmail && !p.FullEmailAllowed || p.ExpectedVersion != in.ExpectedVersion || p.RuntimeVersion != in.RuntimeVersion || p.ProfileID == nil || *p.ProfileID != in.ProfileID || p.PolicyVersion != in.PolicyVersion {
		return mailprocessing.Run{}, mailprocessing.ErrConflict
	}
	var credential string
	if e = tx.QueryRow(ctx, `SELECT c.id FROM mail_accounts a JOIN mail_account_credentials c ON c.account_id=a.id AND c.version=a.credential_version WHERE a.id=$1 AND c.owner_id=$2 AND c.state='active' FOR SHARE OF c`, account, owner).Scan(&credential); e != nil {
		return mailprocessing.Run{}, processingError(e)
	}
	ids := []string{}
	skipped := 0
	if request.MessageID != "" {
		var latest, state string
		e = tx.QueryRow(ctx, `SELECT id,state FROM mail_processing_items WHERE message_id=$1 AND owner_id=$2 AND account_id=$3 AND state IN ('succeeded','not_related','failed','unknown') ORDER BY created_at DESC,id DESC LIMIT 1`, request.MessageID, owner, account).Scan(&latest, &state)
		if errors.Is(e, pgx.ErrNoRows) {
			return mailprocessing.Run{}, mailprocessing.ErrConflict
		}
		if e != nil {
			return mailprocessing.Run{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
		}
		if latest != request.ExpectedResultID || (state != "failed" && state != "unknown") || state == "unknown" && !request.ConfirmUnknown {
			return mailprocessing.Run{}, mailprocessing.ErrConflict
		}
		var selected bool
		if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM mail_discovered_messages m LEFT JOIN mail_account_folders f ON f.id=m.folder_id AND f.account_id=m.account_id WHERE m.id=$1 AND m.owner_id=$2 AND m.account_id=$3 AND `+processingSourceSelected+`)`, request.MessageID, owner, account).Scan(&selected); e != nil {
			return mailprocessing.Run{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
		}
		if !selected {
			return mailprocessing.Run{}, mailprocessing.ErrConflict
		}
		ids = append(ids, request.MessageID)
	} else if request.Reanalysis {
		rows, err := tx.Query(ctx, `SELECT m.id, `+processingSourceSelected+` AND NOT (`+processingHistoricalDecision+`) FROM mail_discovered_messages m LEFT JOIN mail_account_folders f ON f.id=m.folder_id AND f.account_id=m.account_id JOIN LATERAL(SELECT state,finished_at FROM mail_processing_items i WHERE i.owner_id=m.owner_id AND i.message_id=m.id AND i.state<>'cancelled' ORDER BY i.created_at DESC,i.id DESC LIMIT 1) latest ON true WHERE m.owner_id=$1 AND m.account_id=$2 AND latest.state IN ('succeeded','not_related') AND latest.finished_at<$3::timestamptz ORDER BY m.created_at,m.id`, owner, account, request.Before)
		if err != nil {
			return mailprocessing.Run{}, processingError(err)
		}
		for rows.Next() {
			var id string
			var eligible bool
			if err = rows.Scan(&id, &eligible); err != nil {
				rows.Close()
				return mailprocessing.Run{}, processingError(err)
			}
			if eligible {
				ids = append(ids, id)
			} else {
				skipped++
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return mailprocessing.Run{}, processingError(err)
		}
		in.MaxMessages = len(ids)
	} else if request.RetryAll {
		rows, e := tx.Query(ctx, importHistoryCTE+`SELECT m.id FROM mail_discovered_messages m LEFT JOIN mail_account_folders f ON f.id=m.folder_id AND f.account_id=m.account_id JOIN LATERAL(SELECT state FROM mail_processing_items i WHERE i.owner_id=m.owner_id AND i.message_id=m.id AND i.state<>'cancelled' ORDER BY i.created_at DESC,i.id DESC LIMIT 1) latest ON true WHERE m.owner_id=$1 AND m.account_id=$2::text::uuid AND ($3='' OR EXISTS(SELECT 1 FROM members membership WHERE membership.history_id=$3 AND membership.message_id=m.id)) AND latest.state='failed' AND `+processingSourceSelected+` ORDER BY m.created_at,m.id`, owner, account, in.HistoryID)
		if e != nil {
			return mailprocessing.Run{}, processingError(e)
		}
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				rows.Close()
				return mailprocessing.Run{}, processingError(e)
			}
			ids = append(ids, id)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return mailprocessing.Run{}, processingError(e)
		}
		in.MaxMessages = len(ids)
	} else {
		rows, e := tx.Query(ctx, `SELECT m.id FROM mail_discovered_messages m LEFT JOIN mail_account_folders f ON f.id=m.folder_id AND f.account_id=m.account_id WHERE m.owner_id=$1 AND m.account_id=$2 AND `+processingSourceSelected+` AND `+processingPending+` ORDER BY m.created_at,m.id LIMIT $3`, owner, account, in.MaxMessages)
		if e != nil {
			return mailprocessing.Run{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
		}
		for rows.Next() {
			var id string
			if diagnosticErr := rows.Scan(&id); diagnosticErr != nil {
				rows.Close()
				return mailprocessing.Run{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, diagnosticErr)
			}
			ids = append(ids, id)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return mailprocessing.Run{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
		}
	}
	if len(ids) == 0 {
		return mailprocessing.Run{}, mailprocessing.ErrConflict
	}
	run, e := scanProcessingRun(tx.QueryRow(ctx, `INSERT INTO mail_processing_runs(id,owner_id,account_id,request_id,request_doc,config_version,credential_id,runtime_version,profile_id,policy_version,max_messages,total_count,state)VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'queued') RETURNING `+processingRunColumns, uuid.NewString(), owner, account, in.RequestID, raw, in.ExpectedVersion, credential, in.RuntimeVersion, in.ProfileID, in.PolicyVersion, in.MaxMessages, len(ids)))
	if e != nil {
		return mailprocessing.Run{}, e
	}
	if request.RetryAll || request.Reanalysis {
		// Snapshot all selected failures in one statement so the HTTP deadline
		// does not turn the number of round trips into an implicit page limit.
		if _, e = tx.Exec(ctx, `INSERT INTO mail_processing_items(id,owner_id,account_id,run_id,message_id,state) SELECT gen_random_uuid(),$1,$2,$3,message_id,'queued' FROM unnest($4::uuid[]) AS message_id`, owner, account, run.ID, ids); e != nil {
			return mailprocessing.Run{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
		}
	} else {
		for _, id := range ids {
			if _, e = tx.Exec(ctx, `INSERT INTO mail_processing_items(id,owner_id,account_id,run_id,message_id,state)VALUES($1,$2,$3,$4,$5,'queued')`, uuid.NewString(), owner, account, run.ID, id); e != nil {
				return mailprocessing.Run{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
			}
		}
	}
	action := "processing_requested"
	if request.MessageID != "" || request.RetryAll || request.Reanalysis {
		action = "processing_retried"
	}
	if e = auditProcessing(ctx, tx, owner, account, run.ID, action); e != nil {
		return mailprocessing.Run{}, e
	}
	if request.RetryAll || request.Reanalysis {
		batch := mailprocessing.RetryBatch{Run: run, AcceptedCount: len(ids), SkippedCount: skipped}
		// Queued selected messages no longer count as failures; any current
		// failures left behind are outside the connection's selected source.
		if !request.Reanalysis {
			e = tx.QueryRow(ctx, importHistoryCTE+`SELECT count(*) FROM mail_discovered_messages m JOIN LATERAL(SELECT state FROM mail_processing_items i WHERE i.owner_id=m.owner_id AND i.message_id=m.id AND i.state<>'cancelled' ORDER BY i.created_at DESC,i.id DESC LIMIT 1) latest ON true WHERE m.owner_id=$1 AND m.account_id=$2::text::uuid AND ($3='' OR EXISTS(SELECT 1 FROM members membership WHERE membership.history_id=$3 AND membership.message_id=m.id)) AND latest.state='failed'`, owner, account, in.HistoryID).Scan(&batch.SkippedCount)
		}
		if e != nil {
			return mailprocessing.Run{}, processingError(e)
		}
		response, _ := json.Marshal(batch)
		if _, e = tx.Exec(ctx, `INSERT INTO mail_processing_retry_batches(owner_id,account_id,request_id,request_doc,response_doc)VALUES($1,$2,$3,$4,$5)`, owner, account, in.RequestID, raw, response); e != nil {
			return mailprocessing.Run{}, processingError(e)
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return mailprocessing.Run{}, processingError(e)
	}
	return run, nil
}
func auditProcessing(ctx context.Context, tx pgx.Tx, owner, account, run, action string) error {
	_, e := tx.Exec(ctx, `INSERT INTO mail_processing_audit(id,owner_id,account_id,run_id,action)VALUES($1,$2,$3,$4,$5)`, uuid.NewString(), owner, account, run, action)
	return processingError(e)
}
func (r *MailProcessingRepository) ListRuns(ctx context.Context, owner, account string) ([]mailprocessing.Run, error) {
	tx, e := r.beginAccount(ctx, owner, account)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	rows, e := tx.Query(ctx, `SELECT `+processingRunColumns+` FROM mail_processing_runs WHERE owner_id=$1 AND account_id=$2 ORDER BY created_at DESC,id DESC LIMIT 20`, owner, account)
	if e != nil {
		return nil, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	defer rows.Close()
	out := []mailprocessing.Run{}
	for rows.Next() {
		v, e := scanProcessingRun(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, processingError(rows.Err())
}
func (r *MailProcessingRepository) Results(ctx context.Context, owner, account string) ([]mailprocessing.Result, error) {
	tx, e := r.beginAccount(ctx, owner, account)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	rows, e := tx.Query(ctx, `SELECT id,message_id,state,classification,error_code,events,finished_at,received_at FROM (SELECT DISTINCT ON(message_id) id,message_id,state,classification,error_code,events,finished_at,received_at FROM mail_processing_items WHERE owner_id=$1 AND account_id=$2 AND state IN ('succeeded','not_related','failed','unknown') ORDER BY message_id,created_at DESC,id DESC) latest ORDER BY finished_at DESC,id DESC LIMIT 100`, owner, account)
	if e != nil {
		return nil, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	defer rows.Close()
	out := []mailprocessing.Result{}
	for rows.Next() {
		var v mailprocessing.Result
		var raw []byte
		if err := rows.Scan(&v.ID, &v.MessageID, &v.State, &v.Classification, &v.ErrorCode, &raw, &v.FinishedAt, &v.ReceivedAt); err != nil {
			return nil, diagnostics.Wrap(mailprocessing.ErrUnavailable, err)
		}
		if err := json.Unmarshal(raw, &v.Events); err != nil {
			return nil, diagnostics.Wrap(mailprocessing.ErrUnavailable, err)
		}
		if v.Events == nil {
			v.Events = []ai.Event{}
		}
		out = append(out, v)
	}
	return out, processingError(rows.Err())
}
func (r *MailProcessingRepository) Cancel(ctx context.Context, owner, account, run string) (mailprocessing.Run, error) {
	if !mailprocessing.ValidID(run) {
		return mailprocessing.Run{}, mailprocessing.ErrInvalid
	}
	tx, e := r.beginAccount(ctx, owner, account)
	if e != nil {
		return mailprocessing.Run{}, e
	}
	defer tx.Rollback(ctx)
	v, e := scanProcessingRun(tx.QueryRow(ctx, `SELECT `+processingRunColumns+` FROM mail_processing_runs WHERE id=$1 AND owner_id=$2 AND account_id=$3 FOR UPDATE`, run, owner, account))
	if e != nil {
		return v, e
	}
	if v.State != "queued" && v.State != "leased" && v.State != "running" {
		return v, mailprocessing.ErrConflict
	}
	if e = stopProcessing(ctx, tx, run, "cancelled", "cancelled"); e != nil {
		return mailprocessing.Run{}, e
	}
	if e = auditProcessing(ctx, tx, owner, account, run, "processing_cancelled"); e != nil {
		return mailprocessing.Run{}, e
	}
	v, e = scanProcessingRun(tx.QueryRow(ctx, `SELECT `+processingRunColumns+` FROM mail_processing_runs WHERE id=$1`, run))
	if e != nil {
		return v, e
	}
	if e = tx.Commit(ctx); e != nil {
		return mailprocessing.Run{}, processingError(e)
	}
	return v, nil
}
func stopProcessing(ctx context.Context, tx pgx.Tx, id, state, code string) error {
	_, e := tx.Exec(ctx, `SELECT stop_mail_processing($1,$2,$3)`, id, state, code)
	if e == nil && code == "lease_expired" {
		// A worker can disappear after BeginCall and never run FinishCall. Keep
		// its charge uncertain, close the calling marker atomically with the run,
		// and allow a later usage revision without reviving the expired work.
		e = closeCallsWithAnalytics(ctx, tx, `UPDATE ai_calls c SET status='unknown',outcome='lease_expired',finished_at=clock_timestamp(),updated_at=clock_timestamp() FROM mail_processing_items i WHERE i.run_id=$1 AND c.operation_id=i.id AND c.scope='user' AND c.consuming_user_id=i.owner_id AND c.status='calling' RETURNING c.id`, id)
	}
	return processingError(e)
}
