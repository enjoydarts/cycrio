package database

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/enjoydarts/cycrio/internal/ai"
	"github.com/enjoydarts/cycrio/internal/airuntime"
	"github.com/enjoydarts/cycrio/internal/diagnostics"
	"github.com/enjoydarts/cycrio/internal/mailcontent"
	"github.com/enjoydarts/cycrio/internal/mailprocessing"
	"github.com/enjoydarts/cycrio/internal/mailsync"
	"github.com/enjoydarts/cycrio/internal/modelcatalog"
	"github.com/enjoydarts/cycrio/internal/subscriptionprompts"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type lockedProcessing struct {
	work                                                                            mailprocessing.Work
	state, lease, userState, accountState, credentialID                             string
	sourceBlocked                                                                   string
	configVersion, accountVersion, credentialVersion, runtimeVersion, policyVersion int64
	alive, valid                                                                    bool
	automation                                                                      string
	generation, automationVersion                                                   int64
	reanalysis, protected                                                           bool
}

// Every worker transition locks user -> account -> run -> settings -> policy ->
// models -> keys. The clock is read in a separate statement after all locks.
func (r *MailProcessingRepository) lockWork(ctx context.Context, id string, attempts ...string) (pgx.Tx, lockedProcessing, error) {
	var w lockedProcessing
	attempt := ""
	if len(attempts) > 0 {
		attempt = attempts[0]
	}
	if !mailprocessing.ValidID(id) || attempt != "" && !mailprocessing.ValidID(attempt) {
		return nil, w, mailprocessing.ErrInvalid
	}
	e := r.pool.QueryRow(ctx, `SELECT owner_id,account_id FROM mail_processing_runs WHERE id=$1`, id).Scan(&w.work.OwnerID, &w.work.Run.AccountID)
	if e != nil {
		return nil, w, processingError(e)
	}
	tx, e := r.pool.Begin(ctx)
	if e != nil {
		return nil, w, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	tx = wrapAnalyticsTx(tx, r.pool)
	fail := func(e error) (pgx.Tx, lockedProcessing, error) { tx.Rollback(ctx); return nil, w, processingError(e) }
	// NO KEY UPDATE excludes user state changes but permits KEY SHARE from
	// provider/model audit foreign keys, avoiding an actor/provider lock cycle.
	if e = tx.QueryRow(ctx, `SELECT state FROM users WHERE id=$1 FOR NO KEY UPDATE`, w.work.OwnerID).Scan(&w.userState); e != nil {
		return fail(e)
	}
	// Serialize account changes without blocking call-attribution FK checks
	// that already retain a model lock while this transition waits for models.
	if e = tx.QueryRow(ctx, `SELECT state,version,credential_version,provider,host,port FROM mail_accounts WHERE id=$1 AND owner_id=$2 FOR NO KEY UPDATE`, w.work.Run.AccountID, w.work.OwnerID).Scan(&w.accountState, &w.accountVersion, &w.credentialVersion, &w.work.Credential.Provider, &w.work.Credential.Host, &w.work.Credential.Port); e != nil {
		return fail(e)
	}
	if e = lockAutomation(ctx, tx, w.work.OwnerID, w.work.Run.AccountID); e != nil {
		return fail(e)
	}
	var profileID string
	var requestDoc []byte
	if e = tx.QueryRow(ctx, `SELECT state,config_version,credential_id,runtime_version,profile_id,policy_version,coalesce(lease_id::text,''),request_doc,coalesce(automation_id::text,''),coalesce(automation_generation,0),coalesce(automation_version,0) FROM mail_processing_runs WHERE id=$1 FOR UPDATE`, id).Scan(&w.state, &w.configVersion, &w.credentialID, &w.runtimeVersion, &profileID, &w.policyVersion, &w.lease, &requestDoc, &w.automation, &w.generation, &w.automationVersion); e != nil {
		return fail(e)
	}
	var request processingRequest
	if err := json.Unmarshal(requestDoc, &request); err != nil {
		return fail(diagnostics.Wrap(mailprocessing.ErrUnavailable, err))
	}
	w.work.FullEmail = request.Input.FullEmail
	w.reanalysis = request.Reanalysis
	w.work.Automatic = w.automation != ""
	w.work.Run, e = scanProcessingRun(tx.QueryRow(ctx, `SELECT `+processingRunColumns+` FROM mail_processing_runs WHERE id=$1`, id))
	if e != nil {
		return fail(e)
	}
	state, p, e := processingState(ctx, tx, true)
	if e != nil {
		return fail(e)
	}
	w.work.Profile = p
	automaticValid := true
	if w.automation != "" {
		if e = tx.QueryRow(ctx, `SELECT state='enabled' AND generation=$2 AND version=$3 FROM mail_automations WHERE id=$1`, w.automation, w.generation, w.automationVersion).Scan(&automaticValid); e != nil {
			return fail(e)
		}
	}
	w.valid = automaticValid && w.userState == "active" && w.accountState == "ready" && w.configVersion == w.accountVersion && (w.automation != "" || state.RuntimeVersion == w.runtimeVersion) && state.Profile != nil && state.Profile.ID == profileID && state.Policy.Enabled && state.Policy.Version == w.policyVersion && (!w.work.FullEmail || state.Policy.FullEmailAllowed) && mailprocessing.StandardProofCurrent(*state.Policy)
	w.valid = w.valid && (!request.Reanalysis || request.PromptVersion == subscriptionprompts.Version)
	if w.valid {
		if e = runtimeProfileReady(ctx, tx, p, true, true); e != nil {
			if errors.Is(e, airuntime.ErrUnavailable) {
				return fail(e)
			}
			w.valid = false
		}
	}
	if w.valid {
		w.sourceBlocked, e = processingSourceBlockedReason(ctx, tx, w.work.OwnerID, w.work.Run.AccountID, w.work.Credential.Provider, w.work.Credential.Host, p, *state.Policy, true)
		if e != nil {
			return fail(e)
		}
		w.valid = w.sourceBlocked == ""
		w.work.GmailAIAllowed = w.valid && w.work.Credential.Provider == "gmail"
	}
	c := &w.work.Credential
	e = tx.QueryRow(ctx, `SELECT id,owner_id,account_id,version,key_id,ciphertext FROM mail_account_credentials WHERE id=$1 AND owner_id=$2 AND account_id=$3 AND version=$4 AND state='active' FOR SHARE`, w.credentialID, w.work.OwnerID, w.work.Run.AccountID, w.credentialVersion).Scan(&c.ID, &c.OwnerID, &c.AccountID, &c.Version, &c.Envelope.KeyID, &c.Envelope.Ciphertext)
	if errors.Is(e, pgx.ErrNoRows) {
		w.valid = false
	} else if e != nil {
		return fail(e)
	}
	if e = loadProcessingItem(ctx, tx, &w, id, attempt); e != nil {
		return fail(e)
	}
	if e = tx.QueryRow(ctx, `SELECT coalesce(lease_until>clock_timestamp(),false) FROM mail_processing_runs WHERE id=$1`, id).Scan(&w.alive); e != nil {
		return fail(e)
	}
	return tx, w, nil
}

// The run lock serializes every item transition; each worker supplies its
// immutable attempt identity rather than choosing another running sibling.
func loadProcessingItem(ctx context.Context, tx pgx.Tx, w *lockedProcessing, id, attempt string) error {
	w.work.AttemptID, w.work.MessageID, w.work.FolderID, w.work.FolderName = "", "", "", ""
	w.work.ReaderFolders = nil
	w.protected = false
	var selected *string
	if attempt != "" {
		selected = &attempt
	}
	e := tx.QueryRow(ctx, `SELECT i.id,i.message_id,m.folder_id,m.key_id,m.ciphertext FROM mail_processing_items i JOIN mail_discovered_messages m ON m.id=i.message_id AND m.owner_id=i.owner_id AND m.account_id=i.account_id WHERE i.run_id=$1 AND i.state=CASE WHEN $2='running' THEN 'running' ELSE 'queued' END AND ($3::uuid IS NULL OR i.id=$3::uuid) ORDER BY i.created_at,i.id LIMIT 1`, id, w.state, selected).Scan(&w.work.AttemptID, &w.work.MessageID, &w.work.FolderID, &w.work.Envelope.KeyID, &w.work.Envelope.Ciphertext)
	if errors.Is(e, pgx.ErrNoRows) {
		if attempt != "" {
			return mailprocessing.ErrNotFound
		}
		w.valid = false
	} else if e != nil {
		return e
	}
	if w.work.FolderID != "" {
		if w.reanalysis {
			if e = tx.QueryRow(ctx, `SELECT `+processingHistoricalDecision+` FROM mail_discovered_messages m WHERE m.id=$1 AND m.owner_id=$2`, w.work.MessageID, w.work.OwnerID).Scan(&w.protected); e != nil {
				return e
			}
		}
		var available bool
		if mailsync.APIProvider(w.work.Credential.Provider) {
			// Keep the original folder as the source envelope's AAD. Readers
			// receive every currently eligible discovered membership so removing
			// one label does not hide a message that retains another selected label.
			rows, err := tx.Query(ctx, `SELECT f.name FROM mail_message_folder_memberships member JOIN mail_account_folders f ON f.id=member.folder_id AND f.account_id=member.account_id WHERE member.owner_id=$1 AND member.account_id=$2 AND member.message_id=$3 AND f.selected AND f.available AND f.selectable ORDER BY f.id FOR SHARE OF f`, w.work.OwnerID, w.work.Run.AccountID, w.work.MessageID)
			if err != nil {
				return err
			}
			for rows.Next() {
				var name string
				if err := rows.Scan(&name); err != nil {
					rows.Close()
					return err
				}
				w.work.ReaderFolders = append(w.work.ReaderFolders, name)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			available = len(w.work.ReaderFolders) > 0
			if available {
				w.work.FolderName = w.work.ReaderFolders[0]
			}
		} else {
			e = tx.QueryRow(ctx, `SELECT name,selected AND available AND selectable FROM mail_account_folders WHERE id=$1 AND account_id=$2 FOR SHARE`, w.work.FolderID, w.work.Run.AccountID).Scan(&w.work.FolderName, &available)
		}
		if errors.Is(e, pgx.ErrNoRows) {
			w.valid = false
		} else if e != nil {
			return e
		}
		w.valid = w.valid && available
	}
	if w.automation != "" && w.work.MessageID != "" {
		var member bool
		if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM mail_automation_messages WHERE automation_id=$1 AND generation=$2 AND message_id=$3 AND owner_id=$4 AND account_id=$5)`, w.automation, w.generation, w.work.MessageID, w.work.OwnerID, w.work.Run.AccountID).Scan(&member); e != nil {
			return e
		}
		w.valid = w.valid && member
	}
	return nil
}
func (r *MailProcessingRepository) Claim(ctx context.Context) ([]mailprocessing.Lease, error) {
	rows, e := r.pool.Query(ctx, `SELECT id FROM mail_processing_runs WHERE state='queued' OR (state IN ('leased','running') AND lease_until<=clock_timestamp()) ORDER BY created_at,id LIMIT 100`)
	if e != nil {
		return nil, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if diagnosticErr := rows.Scan(&id); diagnosticErr != nil {
			rows.Close()
			return nil, diagnostics.Wrap(mailprocessing.ErrUnavailable, diagnosticErr)
		}
		ids = append(ids, id)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	out := []mailprocessing.Lease{}
	partial := func(e error) ([]mailprocessing.Lease, error) {
		if len(out) > 0 {
			return out, nil
		}
		return nil, e
	}
	for _, id := range ids {
		tx, w, e := r.lockWork(ctx, id)
		if e != nil {
			return partial(e)
		}
		state := w.state
		if state == "queued" || state == "leased" || state == "running" {
			if !w.valid {
				e = stopInvalidProcessing(ctx, tx, w)
				state = "cancelled"
			} else if state == "running" && !w.alive {
				e = stopProcessing(ctx, tx, id, "failed", "lease_expired")
				state = "failed"
			} else if state == "leased" && !w.alive {
				state = "queued"
			}
		}
		var candidate mailprocessing.Lease
		if e == nil && state == "queued" {
			var held bool
			held, e = stopUnstartedTypeSafeRun(ctx, tx, w)
			if e == nil && !held {
				candidate = mailprocessing.Lease{RunID: id, LeaseID: uuid.NewString()}
				_, e = tx.Exec(ctx, `UPDATE mail_processing_runs SET state='leased',lease_id=$2,lease_until=clock_timestamp()+interval '2 minutes' WHERE id=$1`, id, candidate.LeaseID)
			}
		}
		if e != nil {
			tx.Rollback(ctx)
			return partial(diagnostics.Wrap(mailprocessing.ErrUnavailable, e))
		}
		if e = tx.Commit(ctx); e != nil {
			tx.Rollback(ctx)
			return partial(diagnostics.Wrap(mailprocessing.ErrUnavailable, e))
		}
		if candidate.RunID != "" {
			out = append(out, candidate)
			if len(out) == 10 {
				break
			}
		}
	}
	return out, nil
}

func stopInvalidProcessing(ctx context.Context, tx pgx.Tx, w lockedProcessing) error {
	if w.automation != "" {
		reason := w.sourceBlocked
		if reason == "" {
			reason = "configuration_changed"
		}
		return pauseAutomation(ctx, tx, w.automation, reason)
	}
	reason := w.sourceBlocked
	if reason == "" {
		reason = "configuration_unavailable"
	}
	return stopProcessing(ctx, tx, w.work.Run.ID, "cancelled", reason)
}

func rejectProcessing(ctx context.Context, tx pgx.Tx, l mailprocessing.Lease, w lockedProcessing) error {
	if !w.valid {
		if e := stopInvalidProcessing(ctx, tx, w); e != nil {
			return e
		}
		if e := tx.Commit(ctx); e != nil {
			return processingError(e)
		}
		return mailprocessing.ErrNotFound
	}
	if !w.alive {
		if e := stopProcessing(ctx, tx, l.RunID, "failed", "lease_expired"); e != nil {
			return e
		}
		if e := tx.Commit(ctx); e != nil {
			return processingError(e)
		}
		return mailprocessing.ErrNotFound
	}
	return nil
}

func skipProtectedReanalysis(ctx context.Context, tx pgx.Tx, l mailprocessing.Lease, w lockedProcessing) error {
	if w.reanalysis && w.protected {
		if _, e := tx.Exec(ctx, `UPDATE mail_processing_items SET state='cancelled',error_code='cancelled',finished_at=clock_timestamp() WHERE id=$1 AND state IN ('queued','running')`, w.work.AttemptID); e != nil {
			return processingError(e)
		}
		if e := settleProcessingRun(ctx, tx, l.RunID, false); e != nil {
			return processingError(e)
		}
		if e := tx.Commit(ctx); e != nil {
			return processingError(e)
		}
		return mailprocessing.ErrNotFound
	}
	return nil
}

func stopUnstartedTypeSafeRun(ctx context.Context, tx pgx.Tx, w lockedProcessing) (bool, error) {
	hold, err := typeSafeHold(ctx, tx, w.work.Profile)
	if err != nil || hold == "" {
		return false, err
	}
	return true, stopProcessing(ctx, tx, w.work.Run.ID, "cancelled", hold)
}

func rejectTypeSafeStart(ctx context.Context, tx pgx.Tx, w lockedProcessing) error {
	held, err := stopUnstartedTypeSafeRun(ctx, tx, w)
	if err != nil || !held {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return processingError(err)
	}
	return mailprocessing.ErrNotFound
}

func cancelUnsubmittedTypeSafeAttempt(ctx context.Context, tx pgx.Tx, w lockedProcessing, hold string) error {
	// Preserve every sibling that has already started. Cancel queued snapshots
	// and this child only while no provider call exists for its attempt.
	tag, err := tx.Exec(ctx, `UPDATE mail_processing_items SET state='cancelled',error_code=$3,finished_at=clock_timestamp()
 WHERE run_id=$1 AND (state='queued' OR (id=$2 AND state='running'))
 AND NOT EXISTS(SELECT FROM ai_calls WHERE operation_id=$2)`, w.work.Run.ID, w.work.AttemptID, hold)
	if err != nil {
		return processingError(err)
	}
	if tag.RowsAffected() == 0 {
		return mailprocessing.ErrConflict
	}
	if err = settleProcessingRun(ctx, tx, w.work.Run.ID, true); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return processingError(err)
	}
	return mailprocessing.ErrNotFound
}

func (r *MailProcessingRepository) Start(ctx context.Context, l mailprocessing.Lease) (mailprocessing.Work, error) {
	if !mailprocessing.ValidID(l.LeaseID) {
		return mailprocessing.Work{}, mailprocessing.ErrInvalid
	}
	tx, w, e := r.lockWork(ctx, l.RunID)
	if e != nil {
		return mailprocessing.Work{}, e
	}
	defer tx.Rollback(ctx)
	if w.state != "leased" || w.lease != l.LeaseID || !w.alive {
		return mailprocessing.Work{}, mailprocessing.ErrNotFound
	}
	if e = rejectProcessing(ctx, tx, l, w); e != nil {
		return mailprocessing.Work{}, e
	}
	if e = rejectTypeSafeStart(ctx, tx, w); e != nil {
		return mailprocessing.Work{}, e
	}
	if e = skipProtectedReanalysis(ctx, tx, l, w); e != nil {
		return mailprocessing.Work{}, e
	}
	if _, e = tx.Exec(ctx, `UPDATE mail_processing_items SET state='running' WHERE id=$1 AND state='queued'`, w.work.AttemptID); e != nil {
		return mailprocessing.Work{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	if _, e = tx.Exec(ctx, `UPDATE mail_processing_runs SET state='running',started_at=coalesce(started_at,clock_timestamp()),lease_until=clock_timestamp()+interval '6 minutes' WHERE id=$1`, l.RunID); e != nil {
		return mailprocessing.Work{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	if e = tx.Commit(ctx); e != nil {
		return mailprocessing.Work{}, processingError(e)
	}
	return w.work, nil
}
func (r *MailProcessingRepository) BeginCall(ctx context.Context, l mailprocessing.Lease, stage string) (airuntime.Call, error) {
	return r.beginCall(ctx, l, stage, 0)
}

func (r *MailProcessingRepository) BeginOversizedExtraction(ctx context.Context, l mailprocessing.Lease, inputBytes int) (airuntime.Call, error) {
	if inputBytes <= mailprocessing.LiquidDecisionTextByteLimit || inputBytes > mailcontent.MaxWireBytes {
		return airuntime.Call{}, mailprocessing.ErrInvalid
	}
	return r.beginCall(ctx, l, "extraction", inputBytes)
}

func (r *MailProcessingRepository) beginCall(ctx context.Context, l mailprocessing.Lease, stage string, oversizedInputBytes int) (airuntime.Call, error) {
	if !mailprocessing.ValidID(l.LeaseID) || (stage != "classification" && stage != "extraction") {
		return airuntime.Call{}, mailprocessing.ErrInvalid
	}
	tx, w, e := r.lockWork(ctx, l.RunID, l.AttemptID)
	if e != nil {
		return airuntime.Call{}, e
	}
	defer tx.Rollback(ctx)
	if w.state != "running" || w.lease != l.LeaseID {
		return airuntime.Call{}, mailprocessing.ErrNotFound
	}
	if e = requireProcessingAttempt(ctx, tx, l); e != nil {
		return airuntime.Call{}, e
	}
	if e = rejectProcessing(ctx, tx, l, w); e != nil {
		return airuntime.Call{}, e
	}
	if e = skipProtectedReanalysis(ctx, tx, l, w); e != nil {
		return airuntime.Call{}, e
	}
	if stage == "classification" && w.work.Profile.Primary.Provider == modelcatalog.TypeSafeProvider {
		if err := lockTypeSafeHold(ctx, tx, w.work.Profile.Primary.CredentialID, false); err != nil {
			return airuntime.Call{}, processingError(err)
		}
		hold, err := typeSafeHold(ctx, tx, w.work.Profile)
		if err != nil || hold != "" {
			if err != nil {
				return airuntime.Call{}, err
			}
			return airuntime.Call{}, cancelUnsubmittedTypeSafeAttempt(ctx, tx, w, hold)
		}
	}
	if stage == "extraction" {
		var primaryDone bool
		query := `SELECT EXISTS(SELECT 1 FROM ai_calls WHERE operation_id=$1 AND stage='classification' AND attempt_no=1 AND status='succeeded' AND outcome='success')`
		if oversizedInputBytes != 0 {
			if !mailprocessing.OversizedPrimaryInput(w.work, oversizedInputBytes) {
				return airuntime.Call{}, mailprocessing.ErrConflict
			}
			// A started primary request may have unknown billing or an ambiguous
			// outcome. This path is only for inputs rejected before any such call.
			query = `SELECT NOT EXISTS(SELECT 1 FROM ai_calls WHERE operation_id=$1 AND stage='classification')`
		}
		if e = tx.QueryRow(ctx, query, w.work.AttemptID).Scan(&primaryDone); e != nil {
			return airuntime.Call{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
		}
		if !primaryDone {
			return airuntime.Call{}, mailprocessing.ErrConflict
		}
	}
	ref := w.work.Profile.Primary
	if stage == "extraction" {
		ref = w.work.Profile.Secondary
	}
	var price *string
	if ref.Price != nil {
		price = &ref.Price.ID
	}
	// Lease validation and calling marker are atomic. ai_calls.run_id belongs to
	// admin tests, so attempt identity is carried solely by operation_id here.
	if e = checkAIBudget(ctx, tx, w.work.OwnerID); e != nil {
		return airuntime.Call{}, e
	}
	c, e := scanRuntimeCall(tx.QueryRow(ctx, `INSERT INTO ai_calls(id,operation_id,profile_id,scope,consuming_user_id,initiated_by_user_id,provider,model_id,model_name,requested_model_id,credential_id,price_id,stage,attempt_no,status) VALUES($1,$2,$3,'user',$4,$4,$5,$6,$7,$8,$9,$10,$11,1,'calling') RETURNING `+runtimeCallColumns, uuid.NewString(), w.work.AttemptID, w.work.Profile.ID, w.work.OwnerID, ref.Provider, ref.ID, ref.DisplayName, ref.ModelID, ref.CredentialID, price, stage))
	if e != nil {
		return c, processingError(e)
	}
	// The separate statement also catches a deadline crossed during insertion.
	var alive bool
	if e = tx.QueryRow(ctx, `SELECT lease_until>clock_timestamp() FROM mail_processing_runs WHERE id=$1`, l.RunID).Scan(&alive); e != nil {
		return airuntime.Call{}, diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	if !alive {
		return airuntime.Call{}, mailprocessing.ErrNotFound
	}
	if e = tx.Commit(ctx); e != nil {
		return airuntime.Call{}, processingError(e)
	}
	return c, nil
}
func (r *MailProcessingRepository) FinishCall(ctx context.Context, id string, in airuntime.CallUpdate) (airuntime.Call, error) {
	c, e := (&AIRuntimeRepository{r.pool}).FinishCall(ctx, id, in)
	return c, processingError(e)
}
func validProcessingCompletion(c mailprocessing.Completion) bool {
	label := ""
	if c.Classification != nil {
		label = *c.Classification
		if label != "subscription_related" && label != "not_related" && label != "uncertain" {
			return false
		}
	}
	switch c.State {
	case "succeeded":
		if label != "subscription_related" && label != "uncertain" || c.ErrorCode != "" {
			return false
		}
	case "not_related":
		if label != "not_related" || len(c.Events) != 0 || c.ErrorCode != "" {
			return false
		}
	case "failed", "unknown":
		if c.ErrorCode == "" || len(c.Events) != 0 {
			return false
		}
	default:
		return false
	}
	switch c.ErrorCode {
	case "", "authentication_failed", "tls_failed", "connection_failed", "timeout", "invalid_response", "cancelled", "credentials_unavailable", "source_missing", "uid_validity_changed", "input_too_large", "unsupported_content", "configuration_unavailable", "execution_panic", "recording_failed", "lease_expired", "invalid_request", "transport_error", "request_cancelled", "response_read", "response_too_large", "invalid_json", "provider_http", "provider_error", "model_mismatch", "invalid_output", "refusal", "incomplete", "generation_mismatch", "provider_unavailable", "budget_exceeded", "budget_unknown", "budget_pending", mailprocessing.GmailEligibilityRequired, "reauthorization_required", "gmail_mcp_quota_exceeded", "gmail_mcp_resync_required", "gmail_mcp_content_omitted":
	default:
		if !airuntime.TypeSafeOutcome(c.ErrorCode) {
			return false
		}
	}
	raw, e := json.Marshal(ai.Extraction{Events: c.Events})
	if c.Events == nil {
		raw = []byte(`{"events":[]}`)
	}
	if e != nil {
		return false
	}
	_, e = ai.ValidateExtraction(raw)
	return e == nil
}
func (r *MailProcessingRepository) Finish(ctx context.Context, l mailprocessing.Lease, in mailprocessing.Completion) error {
	if !mailprocessing.ValidID(l.LeaseID) || !validProcessingCompletion(in) {
		return mailprocessing.ErrInvalid
	}
	tx, w, e := r.lockWork(ctx, l.RunID, l.AttemptID)
	if errors.Is(e, mailprocessing.ErrNotFound) {
		return nil
	}
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if w.state != "running" || w.lease != l.LeaseID {
		return nil
	}
	if e = requireProcessingAttempt(ctx, tx, l); e != nil {
		if errors.Is(e, mailprocessing.ErrNotFound) {
			return nil
		}
		return e
	}
	if e = rejectProcessing(ctx, tx, l, w); e != nil {
		if errors.Is(e, mailprocessing.ErrNotFound) {
			return nil
		}
		return e
	}
	raw := []byte(`[]`)
	if in.Events != nil {
		raw, _ = json.Marshal(in.Events)
	}
	if _, e = tx.Exec(ctx, `UPDATE mail_processing_items SET state=$2,classification=$3,error_code=$4,events=$5,received_at=$6,finished_at=clock_timestamp() WHERE id=$1 AND state='running'`, w.work.AttemptID, in.State, in.Classification, in.ErrorCode, raw, in.ReceivedAt); e != nil {
		return diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
	}
	// Mail access can detect a changed generation or invalid credentials before
	// the next UID discovery. Preserve this one result and atomically stop the
	// remaining automatic snapshots; only new explicit scope consent can resume.
	gmailAccessLost := w.work.Credential.Provider == "gmail" && (in.ErrorCode == "reauthorization_required" || in.ErrorCode == "authentication_failed")
	if w.automation != "" && (in.ErrorCode == "uid_validity_changed" || in.ErrorCode == "authentication_failed" || in.ErrorCode == "credentials_unavailable" || in.ErrorCode == "reauthorization_required") {
		if e = pauseAutomation(ctx, tx, w.automation, in.ErrorCode); e != nil {
			return e
		}
		if gmailAccessLost {
			if e = markGmailNeedsReauth(ctx, tx, w.work.OwnerID, w.work.Run.AccountID); e != nil {
				return e
			}
		}
		return processingError(tx.Commit(ctx))
	}
	// Ambiguous or recording failures terminate the run. Unsent items become
	// selectable only through a later explicit request.
	if in.State == "unknown" {
		if e = stopProcessing(ctx, tx, l.RunID, "failed", in.ErrorCode); e != nil {
			return e
		}
	} else {
		related, unrelated, failed := 0, 0, 0
		switch in.State {
		case "succeeded":
			related = 1
		case "not_related":
			unrelated = 1
		case "failed":
			failed = 1
		}
		if _, e = tx.Exec(ctx, `UPDATE mail_processing_runs SET completed_count=completed_count+1,related_count=related_count+$2,unrelated_count=unrelated_count+$3,failed_count=failed_count+$4 WHERE id=$1`, l.RunID, related, unrelated, failed); e != nil {
			return diagnostics.Wrap(mailprocessing.ErrUnavailable, e)
		}
		if e = settleProcessingRun(ctx, tx, l.RunID, false); e != nil {
			return e
		}
	}
	if gmailAccessLost {
		if e = markGmailNeedsReauth(ctx, tx, w.work.OwnerID, w.work.Run.AccountID); e != nil {
			return e
		}
	}
	return processingError(tx.Commit(ctx))
}
