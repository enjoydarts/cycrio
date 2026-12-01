package gmailmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/mailsync"
)

func syntheticMessage(id, label string, at time.Time) string {
	return fmt.Sprintf(`{"id":%q,"labelIds":[%q],"internalDate":%q}`, id, label, fmt.Sprint(at.UnixMilli()))
}

func TestDiscoverExpandsLongThreadsAndAppliesExactJSTWindow(t *testing.T) {
	start := time.Date(2026, 2, 1, 0, 0, 0, 0, time.FixedZone("JST", 9*3600))
	inside := syntheticMessage("first", "INBOX", start)
	before := syntheticMessage("before", "INBOX", start.Add(-time.Millisecond))
	otherLabel := syntheticMessage("other-label", "SENT", start)
	nextDay := syntheticMessage("end", "INBOX", start.Add(24*time.Hour))
	late := syntheticMessage("last", "INBOX", start.Add(24*time.Hour-time.Millisecond))
	messages := strings.Join([]string{inside, before, otherLabel, nextDay, late, `{"id":"draft","labelIds":["INBOX","DRAFT"]}`}, ",")
	var calls []string
	var costs []ToolCost
	client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
		calls = append(calls, req.Params.Name)
		switch req.Params.Name {
		case "search_threads":
			if req.Params.Arguments["query"] != "after:2026/01/30 before:2026/02/03" || req.Params.Arguments["includeTrash"] != true ||
				req.Params.Arguments["view"] != "THREAD_VIEW_METADATA_ONLY" {
				t.Fatalf("wrong query %#v", req)
			}
			if req.Params.Arguments["pageToken"] == nil {
				return toolResult(req, `{"threads":[],"nextPageToken":"next"}`)
			}
			if req.Params.Arguments["pageToken"] != "next" {
				t.Fatalf("wrong continuation %#v", req)
			}
			return toolResult(req, `{"threads":[{"id":"thread1","messageCount":6,"messages":[`+inside+`]}],"resultCountEstimate":"1"}`)
		case "get_thread":
			if req.Params.Arguments["messageFormat"] != "METADATA_ONLY" || req.Params.Arguments["threadId"] != "thread1" {
				t.Fatalf("wrong thread request %#v", req)
			}
			return toolResult(req, `{"id":"thread1","messageCount":6,"messages":[`+messages+`]}`)
		default:
			t.Fatalf("unexpected tool %s", req.Params.Name)
			return nil
		}
	}), func(_ context.Context, cost ToolCost) error {
		costs = append(costs, cost)
		return nil
	})
	req := mailsync.PageRequest{Provider: "gmail", Folder: "INBOX", Since: "2026-02-01", Before: "2026-02-02", Limit: 1}
	p, err := client.Discover(context.Background(), "", nil, req)
	if err != nil || p.Done || !reflect.DeepEqual(p.RemoteIDs, []string{"first"}) || !mailsync.ValidPage(req, p) {
		t.Fatalf("unexpected first page %#v, %v", p, err)
	}
	req.Cursor, req.Initialized = p.Cursor, true
	p, err = client.Discover(context.Background(), "", nil, req)
	if err != nil || !p.Done || !reflect.DeepEqual(p.RemoteIDs, []string{"last"}) || !mailsync.ValidPage(req, p) {
		t.Fatalf("unexpected final page %#v, %v", p, err)
	}
	if !reflect.DeepEqual(calls, []string{"search_threads", "search_threads", "get_thread"}) ||
		!reflect.DeepEqual(costs, []ToolCost{{"search_threads", 10, 700}, {"search_threads", 10, 700}, {"get_thread", 1, 110}}) {
		t.Fatalf("unexpected calls/costs %#v %#v", calls, costs)
	}
}

func TestDiscoverValidatesReceiptViaMetadataAndStopsOnOmission(t *testing.T) {
	start := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	req := mailsync.PageRequest{Provider: "gmail", Mode: "historical", Folder: "INBOX", Since: "2026-02-01", Before: "2026-02-02", Limit: 100}
	for _, tt := range []struct {
		search, message, wantCode string
	}{
		{`{"threads":[{"id":"t","messageCount":1,"messages":[{"id":"m","labelIds":["INBOX"],"date":"2026-02-01T00:00:00Z"}]}]}`, syntheticMessage("m", "INBOX", start), ""},
		{`{"threads":[{"id":"t","messageCount":1,"messages":[{"id":"m","labelIds":["INBOX"]}]}]}`, `{"id":"m","labelIds":["INBOX"],"date":"2026-02-01T00:00:00Z"}`, "invalid_response"},
		{`{"threads":[{"id":"t","messageCount":1,"messages":[{"id":"m","labelIds":null}]}]}`, syntheticMessage("m", "INBOX", start), ""},
		{`{"threads":[{"id":"t","messageCount":1,"messages":[{"id":"m"}]}]}`, `{"id":"m"}`, CodeContentOmitted},
		{`{"resultCountEstimate":"-1"}`, "", "invalid_response"},
		{`{"resultCountEstimate":"1.5"}`, "", "invalid_response"},
		{`{"resultCountEstimate":"9223372036854775808"}`, "", "invalid_response"},
		{`{"omittedContent":{"omittedReasonCounts":[{"reason":"DLP","count":1}]}}`, "", CodeContentOmitted},
	} {
		client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
			switch req.Params.Name {
			case "search_threads":
				return toolResult(req, tt.search)
			case "get_message":
				if req.Params.Arguments["messageId"] != "m" || req.Params.Arguments["messageFormat"] != "METADATA_ONLY" || tt.message == "" {
					t.Fatalf("wrong metadata call %#v", req)
				}
				return toolResult(req, tt.message)
			default:
				t.Fatalf("wrong tool %#v", req)
				return nil
			}
		}), noQuotaLimit)
		p, err := client.Discover(context.Background(), "", nil, req)
		if tt.wantCode == "" && (err != nil || !p.Done || !reflect.DeepEqual(p.RemoteIDs, []string{"m"})) ||
			tt.wantCode != "" && (!hasCode(err, tt.wantCode) || p.Cursor != "" || p.Done) {
			t.Fatalf("unexpected page %#v and error %v (want %s)", p, err, tt.wantCode)
		}
	}
}

func TestDiscoverContinuesAfterReportedOmissions(t *testing.T) {
	inside := syntheticMessage("available", "INBOX", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	calls := 0
	client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
		calls++
		if req.Params.Name != "search_threads" {
			t.Fatalf("unexpected tool %s", req.Params.Name)
		}
		if calls == 1 {
			return toolResult(req, `{"threads":[{"id":"thread","messageCount":1,"messages":[`+inside+`]}],"omittedContent":{"omittedReasonCounts":[{"reason":"SPAM","omittedCount":2}]},"nextPageToken":"next"}`)
		}
		if req.Params.Arguments["pageToken"] != "next" {
			t.Fatal("search did not continue with the returned page token")
		}
		return toolResult(req, `{"resultCountEstimate":"3"}`)
	}), noQuotaLimit)
	req := mailsync.PageRequest{Provider: "gmail", Mode: "historical", Folder: "INBOX", Since: "2026-02-01", Before: "2026-02-02", Limit: 100}
	p, err := client.Discover(context.Background(), "", nil, req)
	if err != nil || !p.Done || !p.GmailSearchPartial || !reflect.DeepEqual(p.RemoteIDs, []string{"available"}) || calls != 2 {
		t.Fatalf("available discovery did not finish: page=%#v, calls=%d, err=%v", p, calls, err)
	}
}

func TestDiscoverReportsEmptySearchWithPositiveEstimate(t *testing.T) {
	client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
		return toolResult(req, `{"resultCountEstimate":"1"}`)
	}), noQuotaLimit)
	req := mailsync.PageRequest{Provider: "gmail", Mode: "historical", Folder: "INBOX", Since: "2026-02-01", Before: "2026-02-02", Limit: 100}
	p, err := client.Discover(context.Background(), "", nil, req)
	if err != nil || !p.Done || !p.GmailSearchPartial || len(p.RemoteIDs) != 0 {
		t.Fatalf("empty search did not finish: page=%#v, err=%v", p, err)
	}
}

func TestDiscoverRestartsExpiredTokenInTheSameWindow(t *testing.T) {
	var tokens []string
	var queries []any
	client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
		token, _ := req.Params.Arguments["pageToken"].(string)
		tokens = append(tokens, token)
		queries = append(queries, req.Params.Arguments["query"])
		switch len(tokens) {
		case 1:
			return toolResult(req, `{"nextPageToken":"expired"}`)
		case 2:
			return response(400, "application/json", `{"error":{"status":"INVALID_ARGUMENT","message":"Invalid page token"}}`)
		default:
			return toolResult(req, `{}`)
		}
	}), noQuotaLimit)
	req := mailsync.PageRequest{Provider: "gmail", Folder: "INBOX", Since: "2026-02-01", Before: "2026-02-02", Limit: 100}
	p, err := client.Discover(context.Background(), "", nil, req)
	if err != nil || !p.Done || !reflect.DeepEqual(tokens, []string{"", "expired", ""}) || queries[0] != queries[1] || queries[1] != queries[2] {
		t.Fatalf("did not safely restart page: %#v %v %#v %#v", p, err, tokens, queries)
	}
}

func TestIncrementalCommitsOnlyOnCompletionAndClampsBootstrapOverlap(t *testing.T) {
	baseline := time.Date(2026, 2, 1, 8, 0, 0, 0, time.UTC)
	now := baseline
	calls := 0
	client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
		calls++
		fresh := syntheticMessage("fresh", "INBOX", baseline)
		prior := syntheticMessage("prior", "INBOX", baseline.Add(-time.Millisecond))
		return toolResult(req, `{"threads":[{"id":"t","messageCount":2,"messages":[`+fresh+","+prior+`]}]}`)
	}), noQuotaLimit)
	client.now = func() time.Time { return now }
	req := mailsync.PageRequest{Provider: "gmail", Mode: "bootstrap", Folder: "INBOX", Limit: 100}
	p, err := client.Discover(context.Background(), "", nil, req)
	if err != nil || !p.Done || calls != 0 || !mailsync.ValidPage(req, p) {
		t.Fatalf("unexpected bootstrap %#v: %v", p, err)
	}
	req.Cursor, req.Mode = p.Cursor, "incremental"
	now = baseline.Add(time.Hour)
	p, err = client.Discover(context.Background(), "", nil, req)
	if err != nil || !p.Done || calls != 1 || !reflect.DeepEqual(p.RemoteIDs, []string{"fresh"}) {
		t.Fatalf("unexpected incremental page %#v: %v", p, err)
	}
	var cursor map[string]json.RawMessage
	_ = json.Unmarshal([]byte(p.Cursor), &cursor)
	if string(cursor["committedWatermark"]) != `"2026-02-01T09:00:00Z"` {
		t.Fatalf("wrong watermark: %s", cursor["committedWatermark"])
	}
	now = baseline.Add(31 * 24 * time.Hour)
	req.Cursor = p.Cursor
	p, err = client.Discover(context.Background(), "", nil, req)
	if !hasCode(err, CodeResyncRequired) || calls != 1 || p.Cursor != "" {
		t.Fatalf("dormant gap should require selected history %#v: %v", p, err)
	}
}

func TestLegacyGmailCursorOnlyRestartsExplicitBoundedDateWindow(t *testing.T) {
	calls := 0
	client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
		calls++
		if req.Params.Arguments["pageToken"] != nil {
			t.Fatalf("REST token was reused: %#v", req)
		}
		return toolResult(req, `{}`)
	}), noQuotaLimit)
	req := mailsync.PageRequest{Provider: "gmail", Mode: "incremental", Cursor: `{"f":"INBOX","m":"incremental","h":"12345"}`, Folder: "INBOX", Limit: 100}
	p, err := client.Discover(context.Background(), "", nil, req)
	if !hasCode(err, CodeResyncRequired) || calls != 0 || p.Cursor != "" {
		t.Fatalf("unexpected legacy incremental result %#v %v", p, err)
	}
	req.Mode, req.Since, req.Before, req.Cursor = "manual", "2026-02-01", "2026-02-02", `{"f":"INBOX","m":"manual","n":"oldRestToken"}`
	p, err = client.Discover(context.Background(), "", nil, req)
	if err != nil || !p.Done || calls != 1 {
		t.Fatalf("unexpected legacy manual result %#v %v", p, err)
	}
}

func TestIncrementalRetainsWindowAndPriorWatermarkAcrossBoundedPages(t *testing.T) {
	baseline := time.Date(2026, 2, 1, 8, 0, 0, 0, time.UTC)
	now := baseline
	tokens := 0
	var query any
	client := NewClient("synthetic-token", mockGoogle(t, true, func(req syntheticRequest) *http.Response {
		tokens++
		if tokens <= toolCallsPerPage {
			query = req.Params.Arguments["query"]
			return toolResult(req, fmt.Sprintf(`{"nextPageToken":"next-%d"}`, tokens))
		}
		if req.Params.Arguments["pageToken"] != fmt.Sprintf("next-%d", toolCallsPerPage) || req.Params.Arguments["query"] != query {
			t.Fatalf("window/token changed after pause: %#v", req)
		}
		return toolResult(req, `{}`)
	}), noQuotaLimit)
	client.now = func() time.Time { return now }
	req := mailsync.PageRequest{Provider: "gmail", Mode: "bootstrap", Folder: "INBOX", Limit: 100}
	boot, err := client.Discover(context.Background(), "", nil, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Mode, req.Cursor = "incremental", boot.Cursor
	now = baseline.Add(1 * time.Hour)
	partial, err := client.Discover(context.Background(), "", nil, req)
	var state scanCursor
	if err != nil || partial.Done || json.Unmarshal([]byte(partial.Cursor), &state) != nil ||
		state.Watermark == nil || !state.Watermark.Equal(baseline) || state.Window == nil || !state.Window.End.Equal(now) {
		t.Fatalf("unexpected partial page %#v: %v", partial, err)
	}
	frozenEnd := now
	now = baseline.Add(7 * 24 * time.Hour)
	req.Cursor, req.Initialized = partial.Cursor, true
	completed, err := client.Discover(context.Background(), "", nil, req)
	state = scanCursor{}
	if err != nil || !completed.Done || json.Unmarshal([]byte(completed.Cursor), &state) != nil ||
		state.Window != nil || state.Watermark == nil || !state.Watermark.Equal(frozenEnd) {
		t.Fatalf("unexpected watermark after resume %#v: %v", completed, err)
	}
}
