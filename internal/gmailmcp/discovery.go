package gmailmcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/enjoydarts/cycrio/internal/mailsync"
)

const (
	cursorTransport     = "gmail_mcp"
	cursorVersion       = 1
	incrementalOverlap  = 48 * time.Hour
	maxDormantInterval  = 30 * 24 * time.Hour
	maxSearchPages      = 1000
	restartLimit        = 2
	threadsPerSearch    = 20
	toolCallsPerPage    = 8
	threadMessagesLimit = 1000
)

var _ mailsync.Scanner = (*Client)(nil)

var tokyo = time.FixedZone("Asia/Tokyo", 9*60*60)

// scanCursor is carried in the existing owner/account/folder-bound encrypted
// cursor envelope. The window is frozen throughout a multi-page run.
type scanCursor struct {
	Transport string      `json:"transport"`
	Version   int         `json:"version"`
	Mode      string      `json:"mode"`
	Folder    string      `json:"folder"`
	Baseline  *time.Time  `json:"baseline,omitempty"`
	Watermark *time.Time  `json:"committedWatermark,omitempty"`
	Window    *scanWindow `json:"window,omitempty"`
}

type scanWindow struct {
	Start     time.Time     `json:"start"`
	End       time.Time     `json:"end"`
	Next      string        `json:"pageToken,omitempty"`
	Visited   []string      `json:"visited,omitempty"`
	Restarts  int           `json:"restarts,omitempty"`
	Exhausted bool          `json:"exhausted,omitempty"`
	Threads   []threadRef   `json:"threads,omitempty"`
	Metadata  []metadataRef `json:"metadata,omitempty"`
	Messages  []string      `json:"pending,omitempty"`
}

type threadRef struct {
	ID    string `json:"id"`
	Count int    `json:"count,omitempty"`
}

type metadataRef struct {
	ID     string `json:"id"`
	Thread string `json:"thread"`
}

type threadData struct {
	ID       string        `json:"id"`
	Count    *int          `json:"messageCount"`
	Messages []messageData `json:"messages"`
}

type searchRequest struct {
	Size         int    `json:"pageSize"`
	Token        string `json:"pageToken,omitempty"`
	Query        string `json:"query"`
	IncludeTrash bool   `json:"includeTrash"`
	View         string `json:"view"`
}

type searchResult struct {
	Threads  []threadData     `json:"threads"`
	Next     string           `json:"nextPageToken"`
	Omitted  *searchOmissions `json:"omittedContent"`
	Estimate *json.Number     `json:"resultCountEstimate"`
}

type searchOmissions struct {
	Reasons []struct {
		Reason string `json:"reason"`
		Count  int32  `json:"omittedCount"`
	} `json:"omittedReasonCounts"`
}

func (c *Client) Discover(ctx context.Context, _ string, _ []byte, r mailsync.PageRequest) (mailsync.Page, error) {
	if !mailsync.ValidRemoteID(r.Folder) || r.Limit < 1 || r.Limit > 100 || len(r.Cursor) > mailsync.MaxCursorBytes {
		return mailsync.Page{}, failure("invalid_response")
	}
	if !supportedLabel(r.Folder) {
		return mailsync.Page{}, failure(CodeContentOmitted)
	}
	now := c.now().UTC().Truncate(time.Millisecond)
	state, err := beginWindow(r, now)
	if err != nil {
		return mailsync.Page{}, err
	}
	p := mailsync.Page{Initialized: true, RemoteIDs: make([]string, 0, r.Limit)}
	if state.Window == nil {
		p.Done = true
	} else {
		ctx, cancel := context.WithTimeout(ctx, operationTimeout)
		defer cancel()
		if err := c.scanPage(ctx, &state, &p, r.Limit); err != nil {
			return mailsync.Page{}, err
		}
	}
	cursor, err := json.Marshal(state)
	if err != nil || len(cursor) > mailsync.MaxCursorBytes {
		return mailsync.Page{}, failure("invalid_response")
	}
	p.Cursor = string(cursor)
	return p, nil
}

func beginWindow(r mailsync.PageRequest, now time.Time) (scanCursor, error) {
	mode := r.Mode
	if mode == "" {
		mode = "manual"
	}
	state := scanCursor{Transport: cursorTransport, Version: cursorVersion, Folder: r.Folder, Mode: mode}
	if mode == "bootstrap" {
		if r.Cursor != "" {
			return state, failure(CodeResyncRequired)
		}
		state.Mode = "incremental"
		state.Baseline, state.Watermark = &now, &now
		return state, nil
	}
	if r.Cursor != "" {
		var stored scanCursor
		if json.Unmarshal([]byte(r.Cursor), &stored) != nil {
			return state, failure("invalid_response")
		}
		if stored.Transport == "" {
			var old struct {
				Folder string `json:"f"`
				Mode   string `json:"m"`
			}
			if json.Unmarshal([]byte(r.Cursor), &old) != nil || old.Folder != r.Folder || old.Mode == "" {
				return state, failure("invalid_response")
			}
			if mode == "incremental" {
				return state, failure(CodeResyncRequired)
			}
			if old.Mode != mode {
				return state, failure("invalid_response")
			}
		} else {
			if stored.Transport != cursorTransport || stored.Version != cursorVersion || stored.Folder != r.Folder || stored.Mode != mode ||
				stored.Window != nil && !stored.Window.valid() {
				return state, failure("invalid_response")
			}
			state = stored
		}
	}
	switch mode {
	case "manual", "historical":
		start, err1 := time.ParseInLocation(time.DateOnly, r.Since, tokyo)
		end, err2 := time.ParseInLocation(time.DateOnly, r.Before, tokyo)
		if err1 != nil || err2 != nil || start.Year() < 1900 || !end.After(start) || end.Sub(start) > 366*24*time.Hour ||
			state.Baseline != nil || state.Watermark != nil {
			return state, failure("invalid_response")
		}
		if state.Window == nil {
			state.Window = &scanWindow{Start: start.UTC(), End: end.UTC()}
		} else if !state.Window.Start.Equal(start) || !state.Window.End.Equal(end) {
			return state, failure("invalid_response")
		}
	case "incremental":
		if state.Baseline == nil || state.Watermark == nil || state.Baseline.IsZero() || state.Watermark.Before(*state.Baseline) {
			return state, failure(CodeResyncRequired)
		}
		start := state.Watermark.Add(-incrementalOverlap)
		if state.Baseline.After(start) {
			start = *state.Baseline
		}
		if state.Window != nil {
			if !state.Window.Start.Equal(start) || !state.Window.End.After(*state.Watermark) ||
				state.Window.End.Sub(*state.Watermark) > maxDormantInterval {
				return state, failure("invalid_response")
			}
		} else if now.Sub(*state.Watermark) > maxDormantInterval {
			return state, failure(CodeResyncRequired)
		} else if now.After(*state.Watermark) {
			state.Window = &scanWindow{Start: start, End: now}
		}
	default:
		return state, failure("invalid_response")
	}
	return state, nil
}

func (w *scanWindow) valid() bool {
	if w.Start.IsZero() || !w.End.After(w.Start) || w.Exhausted && w.Next != "" ||
		w.Next != "" && !validToken(w.Next) || len(w.Visited) > maxSearchPages || w.Restarts < 0 || w.Restarts > restartLimit ||
		len(w.Threads) > threadsPerSearch || len(w.Metadata) > threadMessagesLimit || len(w.Messages) > threadMessagesLimit {
		return false
	}
	for _, ref := range w.Threads {
		if !mailsync.ValidRemoteID(ref.ID) || ref.Count < 0 || ref.Count > threadMessagesLimit {
			return false
		}
	}
	for _, ref := range w.Metadata {
		if !mailsync.ValidRemoteID(ref.ID) || !mailsync.ValidRemoteID(ref.Thread) {
			return false
		}
	}
	for _, id := range w.Messages {
		if !mailsync.ValidRemoteID(id) {
			return false
		}
	}
	return true
}

func (c *Client) scanPage(ctx context.Context, state *scanCursor, p *mailsync.Page, limit int) error {
	w := state.Window
	s := session{client: c}
	seen := make(map[string]bool, limit)
	allowed := map[string]bool{state.Folder: true}
	for calls := 0; ; calls++ {
		for len(w.Messages) > 0 && len(p.RemoteIDs) < limit {
			id := w.Messages[0]
			w.Messages = w.Messages[1:]
			if !seen[id] {
				p.RemoteIDs = append(p.RemoteIDs, id)
				seen[id] = true
			}
		}
		if len(w.Threads) == 0 && len(w.Metadata) == 0 && len(w.Messages) == 0 && w.Exhausted {
			if state.Mode == "incremental" {
				state.Watermark = &w.End
			}
			state.Window = nil
			p.Done = true
			return nil
		}
		if len(p.RemoteIDs) == limit || calls == toolCallsPerPage {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		switch {
		case len(w.Metadata) > 0:
			if err := w.resolveMessage(ctx, &s, allowed); err != nil {
				return err
			}
		case len(w.Threads) > 0:
			if err := w.expandThread(ctx, &s, allowed); err != nil {
				return err
			}
		default:
			if err := w.search(ctx, &s, allowed, p); err != nil {
				return err
			}
		}
	}
}

func (w *scanWindow) search(ctx context.Context, s *session, allowed map[string]bool, p *mailsync.Page) error {
	// The tool accepts calendar dates and does not publish the date timezone.
	// Overfetch days covering the window and timezone offsets, then check
	// each authenticated epoch timestamp against the exact frozen interval.
	first := w.Start.UTC().AddDate(0, 0, -1)
	last := w.End.UTC().AddDate(0, 0, 2)
	if last.Year() > 9999 {
		last = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	query := "after:" + first.Format("2006/01/02") + " before:" + last.Format("2006/01/02")
	var result searchResult
	params := searchRequest{threadsPerSearch, w.Next, query, true, "THREAD_VIEW_METADATA_ONLY"}
	err := s.callTool(ctx, "search_threads", params, &result, "threads", "nextPageToken", "omittedContent", "resultCountEstimate")
	if err != nil {
		if isAdapterError(err, codeInvalidPageToken) {
			if w.Next != "" && w.Restarts < restartLimit {
				w.Next, w.Visited = "", nil
				w.Restarts++
				return nil
			}
			return failure("connection_failed")
		}
		return err
	}
	var estimate int64
	if result.Estimate != nil {
		// Google's protobuf JSON schema represents int64 counts as strings.
		estimate, err = result.Estimate.Int64()
		if err != nil || estimate < 0 {
			return failure("invalid_response")
		}
	}
	if result.Omitted != nil {
		for _, reason := range result.Omitted.Reasons {
			if !validVisibleASCII(reason.Reason, 128) || reason.Count <= 0 {
				return failure(CodeContentOmitted)
			}
		}
	}
	// A reported exclusion does not invalidate the threads that Gmail returned.
	// The estimate is not an exact total. Warn without inventing a count.
	p.GmailSearchPartial = p.GmailSearchPartial || result.Omitted != nil ||
		estimate > 0 && w.Next == "" && len(result.Threads) == 0 && result.Next == ""
	if len(result.Threads) > threadsPerSearch {
		return failure("invalid_response")
	}
	if err := w.advance(result.Next); err != nil {
		return err
	}
	seen := make(map[string]bool, len(result.Threads))
	for _, thread := range result.Threads {
		if !mailsync.ValidRemoteID(thread.ID) || seen[thread.ID] || len(thread.Messages) > 5 ||
			thread.Count != nil && (*thread.Count <= 0 || *thread.Count < len(thread.Messages)) {
			return failure("invalid_response")
		}
		seen[thread.ID] = true
		if thread.Count == nil {
			w.Threads = append(w.Threads, threadRef{ID: thread.ID})
		} else if *thread.Count > threadMessagesLimit {
			return failure(CodeContentOmitted)
		} else if *thread.Count > len(thread.Messages) {
			w.Threads = append(w.Threads, threadRef{ID: thread.ID, Count: *thread.Count})
		} else if err := w.admitMessages(thread, allowed); err != nil {
			return err
		}
	}
	return nil
}

func (w *scanWindow) advance(next string) error {
	if next == "" {
		w.Next, w.Visited, w.Exhausted = "", nil, true
		return nil
	}
	if !validToken(next) || len(w.Visited) == maxSearchPages {
		return failure("invalid_response")
	}
	digest := sha256.Sum256([]byte(next))
	key := base64.RawURLEncoding.EncodeToString(digest[:])
	for _, visit := range w.Visited {
		if visit == key {
			return failure("invalid_response")
		}
	}
	w.Visited = append(w.Visited, key)
	w.Next = next
	return nil
}

func (w *scanWindow) expandThread(ctx context.Context, s *session, allowed map[string]bool) error {
	ref := w.Threads[0]
	params := struct {
		Thread string `json:"threadId"`
		Format string `json:"messageFormat"`
	}{ref.ID, "METADATA_ONLY"}
	var thread threadData
	if err := s.callTool(ctx, "get_thread", params, &thread, "id"); err != nil {
		return err
	}
	if thread.ID != ref.ID || thread.Count == nil || *thread.Count <= 0 {
		return failure("invalid_response")
	}
	if *thread.Count != len(thread.Messages) || *thread.Count < ref.Count || len(thread.Messages) > threadMessagesLimit {
		return failure(CodeContentOmitted)
	}
	w.Threads = w.Threads[1:]
	return w.admitMessages(thread, allowed)
}

func (w *scanWindow) admitMessages(thread threadData, allowed map[string]bool) error {
	seen := make(map[string]bool, len(thread.Messages))
	for _, msg := range thread.Messages {
		if !mailsync.ValidRemoteID(msg.ID) || seen[msg.ID] || msg.ThreadID != "" && msg.ThreadID != thread.ID {
			return failure("invalid_response")
		}
		seen[msg.ID] = true
		if msg.Labels == nil {
			w.Metadata = append(w.Metadata, metadataRef{ID: msg.ID, Thread: thread.ID})
			continue
		}
		member, err := allowedMessage(msg.Labels, allowed)
		if err != nil {
			return err
		}
		if !member {
			continue
		}
		if msg.InternalDate == nil {
			w.Metadata = append(w.Metadata, metadataRef{ID: msg.ID, Thread: thread.ID})
		} else if err := w.admitMessage(msg); err != nil {
			return err
		}
	}
	return nil
}

func (w *scanWindow) resolveMessage(ctx context.Context, s *session, allowed map[string]bool) error {
	ref := w.Metadata[0]
	var msg messageData
	if err := s.callTool(ctx, "get_message", messageRequest{ref.ID, "METADATA_ONLY"}, &msg, "id"); err != nil {
		return err
	}
	if msg.ID != ref.ID || msg.ThreadID != "" && msg.ThreadID != ref.Thread {
		return failure("invalid_response")
	}
	member, err := allowedMessage(msg.Labels, allowed)
	if err != nil {
		return err
	}
	w.Metadata = w.Metadata[1:]
	if !member {
		return nil
	}
	return w.admitMessage(msg)
}

func (w *scanWindow) admitMessage(msg messageData) error {
	at, err := receipt(msg.InternalDate)
	if err != nil {
		return err
	}
	if !at.Before(w.Start) && at.Before(w.End) {
		w.Messages = append(w.Messages, msg.ID)
	}
	return nil
}
