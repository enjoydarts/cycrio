package gmailmcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/enjoydarts/cycrio/internal/mailcontent"
)

type syntheticHTTP func(*http.Request) (*http.Response, error)

func (f syntheticHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type syntheticRequest struct {
	Method string `json:"method"`
	ID     int    `json:"id"`
	Params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	} `json:"params"`
}

func response(status int, contentType, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {contentType}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func rpcResult(id int, result string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, id, result)
}

func mockGoogle(t *testing.T, withSession bool, tool func(syntheticRequest) *http.Response) *http.Client {
	t.Helper()
	return &http.Client{Transport: syntheticHTTP(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != "https://gmailmcp.googleapis.com/mcp/v1" ||
			r.Header.Get("Authorization") != "Bearer synthetic-token" || r.Header.Get("Accept") != "application/json, text/event-stream" {
			t.Fatalf("wrong destination or headers: %s %s", r.Method, r.URL)
		}
		var req syntheticRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Method != "initialize" && (r.Header.Get("Mcp-Protocol-Version") != "2025-06-18" ||
			withSession && r.Header.Get("Mcp-Session-Id") != "fake-session") {
			t.Fatal("negotiated headers absent")
		}
		switch req.Method {
		case "initialize":
			reply := response(200, "application/json", rpcResult(req.ID, `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"synthetic","version":"1.0.0"}}`))
			if withSession {
				reply.Header.Set("Mcp-Session-Id", "fake-session")
			}
			return reply, nil
		case "notifications/initialized":
			return response(202, "", ""), nil
		case "tools/list":
			return response(200, "application/json", rpcResult(req.ID, `{"tools":[{"name":"list_labels","inputSchema":{"type":"object"}},{"name":"get_message","inputSchema":{"type":"object"}},{"name":"search_threads","inputSchema":{"type":"object"}},{"name":"get_thread","inputSchema":{"type":"object"}},{"name":"send_message"}]}`)), nil
		case "tools/call":
			return tool(req), nil
		default:
			t.Fatalf("wrong MCP method %q", req.Method)
			return nil, nil
		}
	})}
}

func toolResult(req syntheticRequest, payload string) *http.Response {
	return response(200, "application/json", rpcResult(req.ID, `{"structuredContent":`+payload+`}`))
}

func noQuotaLimit(context.Context, ToolCost) error { return nil }

func hasCode(err error, code string) bool {
	var adapterErr mailaccounts.AdapterError
	return errors.As(err, &adapterErr) && adapterErr.Code == code
}

func TestCheckReservesQuotaBeforeCallingListedReadOnlyTool(t *testing.T) {
	var costs []ToolCost
	client := NewClient("synthetic-token", mockGoogle(t, true, func(req syntheticRequest) *http.Response {
		if req.Params.Name != "list_labels" || req.Params.Arguments == nil || len(costs) != 1 ||
			costs[0] != (ToolCost{Tool: "list_labels", DailyUnits: 1, MinuteUnits: 1}) {
			t.Fatalf("wrong tool or reserve order: %#v %#v", req, costs)
		}
		return response(200, "text/event-stream", ": keepalive\r\n\r\n"+
			"data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\r\n\r\n"+
			"event: message\r\ndata: "+rpcResult(req.ID, `{"structuredContent":{"labels":[{"labelId":"INBOX","name":"Inbox"},{"labelId":"DRAFT","name":"Drafts"}]}}`)+"\r\n\r\n")
	}), func(_ context.Context, cost ToolCost) error {
		costs = append(costs, cost)
		return nil
	})
	folders, err := client.Check(context.Background(), "", nil)
	if err != nil || len(folders) != 2 || folders[0].Name != "INBOX" || !folders[0].Selectable || folders[1].Selectable {
		t.Fatalf("wrong folders: %#v, %v", folders, err)
	}
}

func TestQuotaUnavailablePreventsToolRequest(t *testing.T) {
	reservationFailure := errors.New("synthetic reservation failed")
	for _, reserve := range []ReserveQuota{nil, func(context.Context, ToolCost) error { return reservationFailure }} {
		client := NewClient("synthetic-token", mockGoogle(t, false, func(syntheticRequest) *http.Response {
			t.Fatal("tool request reached remote endpoint")
			return nil
		}), reserve)
		_, err := client.Check(context.Background(), "", nil)
		if !errors.Is(err, reservationFailure) && !hasCode(err, "credentials_unavailable") {
			t.Fatalf("wrong failure: %v", err)
		}
	}
}

func TestToolFailureSignalsQuotaWithoutLeakingContent(t *testing.T) {
	var signals []QuotaSignal
	client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
		reply := response(429, "application/json", `{"error":{"message":"synthetic-body-secret"}}`)
		reply.Header.Set("Retry-After", "120")
		return reply
	}), noQuotaLimit, func(_ context.Context, signal QuotaSignal) { signals = append(signals, signal) })
	_, err := client.Check(context.Background(), "", nil)
	if !hasCode(err, "gmail_mcp_quota_exceeded") || strings.Contains(err.Error(), "synthetic-body-secret") ||
		len(signals) != 1 || signals[0] != (QuotaSignal{Tool: "list_labels", Status: 429, RetryAfter: 2 * time.Minute, QuotaExceeded: true}) {
		t.Fatalf("wrong quota failure: %v %#v", err, signals)
	}
}

func TestCheckDoesNotFollowRedirect(t *testing.T) {
	calls := 0
	h := &http.Client{Transport: syntheticHTTP(func(r *http.Request) (*http.Response, error) {
		calls++
		reply := response(307, "", "")
		reply.Header.Set("Location", "https://invalid.example/mcp")
		return reply, nil
	})}
	_, err := NewClient("synthetic-token", h, noQuotaLimit).Check(context.Background(), "", nil)
	if calls != 1 || !hasCode(err, "connection_failed") {
		t.Fatalf("unexpected request count or error: %d %v", calls, err)
	}
}

func TestExpiredMCPSessionRenegotiatesAndReservesBeforeEachAttempt(t *testing.T) {
	var reservations, initializations int
	h := mockGoogle(t, true, func(req syntheticRequest) *http.Response {
		if reservations == 1 {
			return response(404, "application/json", `{"synthetic":"expired session"}`)
		}
		if reservations != 2 || initializations != 2 {
			t.Fatalf("unexpected reservation or new-session counts: %d %d", reservations, initializations)
		}
		return toolResult(req, `{}`)
	})
	httpTransport := h.Transport
	h.Transport = syntheticHTTP(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Mcp-Protocol-Version") == "" {
			if r.Header.Get("Mcp-Session-Id") != "" {
				t.Fatal("expired session sent on initialize")
			}
			initializations++
		}
		return httpTransport.RoundTrip(r)
	})
	var signals []QuotaSignal
	client := NewClient("synthetic-token", h, func(context.Context, ToolCost) error {
		reservations++
		return nil
	}, func(_ context.Context, s QuotaSignal) { signals = append(signals, s) })
	_, err := client.Check(context.Background(), "", nil)
	if err != nil || len(signals) != 2 || signals[0].Status != 404 || signals[1].Status != 200 {
		t.Fatalf("wrong expiration recovery: %v %#v", err, signals)
	}
}

func TestMCPErrorAndSchemaFailuresAreSafe(t *testing.T) {
	for _, tt := range []struct {
		code  string
		reply func(syntheticRequest) *http.Response
	}{
		{"reauthorization_required", func(req syntheticRequest) *http.Response {
			return response(401, "application/json", `{"error":"synthetic confidential text"}`)
		}},
		{"authentication_failed", func(req syntheticRequest) *http.Response {
			return response(403, "application/json", `{"error":{"status":"PERMISSION_DENIED"}}`)
		}},
		{CodeQuotaExceeded, func(req syntheticRequest) *http.Response {
			return response(403, "application/json", `{"error":{"errors":[{"reason":"userRateLimitExceeded"}]}}`)
		}},
		{CodeQuotaExceeded, func(req syntheticRequest) *http.Response {
			return response(200, "application/json", rpcResult(req.ID, `{"isError":true,"content":[{"type":"text","text":"quota exceeded"}]}`))
		}},
		{"source_missing", func(req syntheticRequest) *http.Response {
			return response(200, "application/json", fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":5,"message":"synthetic confidential text"}}`, req.ID))
		}},
		{"invalid_response", func(req syntheticRequest) *http.Response {
			return response(200, "application/json", rpcResult(req.ID+1, `{}`))
		}},
		{"invalid_response", func(req syntheticRequest) *http.Response {
			return toolResult(req, `{"movedLabels":[{"labelId":"INBOX"}]}`)
		}},
	} {
		t.Run(tt.code, func(t *testing.T) {
			var signal QuotaSignal
			client := NewClient("synthetic-token", mockGoogle(t, false, tt.reply), noQuotaLimit, func(_ context.Context, v QuotaSignal) { signal = v })
			_, err := client.Check(context.Background(), "", nil)
			if !hasCode(err, tt.code) || signal.QuotaExceeded != (tt.code == CodeQuotaExceeded) {
				t.Fatalf("wrong failure or signal: %v %#v", err, signal)
			}
		})
	}
}

func TestOversizedEventStreamStopsAtWireLimit(t *testing.T) {
	client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
		return response(200, "text/event-stream", "data: "+strings.Repeat("x", maxResponseBytes))
	}), noQuotaLimit)
	_, err := client.Check(context.Background(), "", nil)
	if !hasCode(err, "input_too_large") {
		t.Fatalf("oversized response not detected: %v", err)
	}
}

func TestReadMessagePreservesReceiptAndNormalizesMIME(t *testing.T) {
	raw := "Subject: never expose\r\nContent-Type: multipart/mixed; boundary=x\r\n\r\n" +
		"--x\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n<p>領収書</p>\r\n" +
		"--x\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=receipt.txt\r\n\r\nattachment-data\r\n--x--\r\n"
	client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
		if req.Params.Name != "get_message" || req.Params.Arguments["messageId"] != "m1" || req.Params.Arguments["messageFormat"] != "RAW" {
			t.Fatalf("wrong tool request: %#v", req)
		}
		payload := fmt.Sprintf(`{"id":"m1","labelIds":["INBOX"],"internalDate":"1767225600000","raw":%q}`, base64.URLEncoding.EncodeToString([]byte(raw)))
		wrapper, _ := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": payload}}})
		return response(200, "application/json", rpcResult(req.ID, string(wrapper)))
	}), noQuotaLimit)
	msg, err := client.ReadMessage(context.Background(), "", nil, mailcontent.Source{Folder: "INBOX", RemoteID: "m1", FullEmail: true})
	if err != nil || msg.ReceivedAt == nil || !msg.ReceivedAt.Equal(time.UnixMilli(1767225600000)) || string(msg.Text) != "領収書" {
		t.Fatalf("wrong normalized message: %#v %q %v", msg, msg.Text, err)
	}
}

func TestReadMessageRejectsChangedMembershipAndUnknownReceipt(t *testing.T) {
	for _, tc := range []struct{ payload, code string }{
		{`{"id":"m1","labelIds":["SENT"],"internalDate":"1767225600000","raw":"ignored"}`, "source_missing"},
		{`{"id":"different","labelIds":["INBOX"],"internalDate":"1767225600000","raw":"ignored"}`, "invalid_response"},
		{`{"id":"m1","labelIds":["DRAFT","INBOX"],"internalDate":"1767225600000","raw":"ignored"}`, "source_missing"},
		{`{"id":"m1","labelIds":["INBOX"],"date":"2026-01-01T00:00:00Z","raw":"ignored"}`, "invalid_response"},
	} {
		client := NewClient("synthetic-token", mockGoogle(t, false, func(req syntheticRequest) *http.Response {
			return toolResult(req, tc.payload)
		}), noQuotaLimit)
		msg, err := client.ReadMessage(context.Background(), "", nil, mailcontent.Source{AllowedFolders: []string{"INBOX"}, Folder: "INBOX", RemoteID: "m1"})
		if !hasCode(err, tc.code) || msg.Text != nil || msg.ReceivedAt != nil {
			t.Fatalf("unexpected message or code: %#v %v (want %s)", msg, err, tc.code)
		}
	}
}
