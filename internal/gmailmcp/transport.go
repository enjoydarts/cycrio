package gmailmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/enjoydarts/cycrio/internal/mailcontent"
)

const (
	preferredProtocol    = "2025-11-25"
	maxResponseBytes     = 3 * mailcontent.MaxWireBytes
	maxErrorBytes        = 64 << 10
	codeInvalidPageToken = "gmail_mcp_invalid_page_token"
	codeSessionExpired   = "gmail_mcp_session_expired"
)

var readTools = map[string]ToolCost{
	"list_labels":    {Tool: "list_labels", DailyUnits: 1, MinuteUnits: 1},
	"search_threads": {Tool: "search_threads", DailyUnits: 10, MinuteUnits: 700},
	"get_thread":     {Tool: "get_thread", DailyUnits: 1, MinuteUnits: 110},
	"get_message":    {Tool: "get_message", DailyUnits: 1, MinuteUnits: 60},
}

type session struct {
	client      *Client
	version, id string
	sequence    int
}

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type remoteError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Result  json.RawMessage `json:"result"`
	Error   *remoteError    `json:"error"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResponse struct {
	Structured json.RawMessage `json:"structuredContent"`
	Content    []toolContent   `json:"content"`
	IsError    bool            `json:"isError"`
}

func (s *session) start(ctx context.Context) error {
	var initialized struct {
		Version      string `json:"protocolVersion"`
		Capabilities struct {
			Tools *struct{} `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	params := map[string]any{
		"protocolVersion": preferredProtocol,
		"capabilities":    struct{}{},
		"clientInfo":      map[string]string{"name": "cycrio", "version": "1.0.0"},
	}
	if err := s.exchange(ctx, "initialize", params, &initialized, ""); err != nil {
		return err
	}
	switch initialized.Version {
	case preferredProtocol, "2025-06-18", "2025-03-26":
	default:
		return failure("invalid_response")
	}
	if initialized.Capabilities.Tools == nil || initialized.ServerInfo.Name == "" || initialized.ServerInfo.Version == "" {
		return failure("invalid_response")
	}
	s.version = initialized.Version
	if err := s.exchange(ctx, "notifications/initialized", nil, nil, ""); err != nil {
		return err
	}
	return s.verifyTools(ctx)
}

func (s *session) verifyTools(ctx context.Context) error {
	seen := make(map[string]bool, len(readTools))
	tokens := make(map[string]bool)
	next := ""
	for range 20 {
		var page struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Type string `json:"type"`
				} `json:"inputSchema"`
			} `json:"tools"`
			Next string `json:"nextCursor"`
		}
		params := struct {
			Cursor string `json:"cursor,omitempty"`
		}{next}
		if err := s.exchange(ctx, "tools/list", params, &page, ""); err != nil {
			return err
		}
		for _, tool := range page.Tools {
			if _, required := readTools[tool.Name]; required {
				if seen[tool.Name] || tool.InputSchema.Type != "object" {
					return failure("invalid_response")
				}
				seen[tool.Name] = true
			}
		}
		if page.Next == "" {
			if len(seen) == len(readTools) {
				return nil
			}
			return failure("invalid_response")
		}
		if !validToken(page.Next) || tokens[page.Next] {
			return failure("invalid_response")
		}
		tokens[page.Next] = true
		next = page.Next
	}
	return failure("invalid_response")
}

func (s *session) callTool(ctx context.Context, name string, arguments, result any, knownFields ...string) error {
	cost, ok := readTools[name]
	if !ok {
		return failure("invalid_response")
	}
	if s.client.token == "" || s.client.reserve == nil {
		return failure("credentials_unavailable")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	params := struct {
		Name      string `json:"name"`
		Arguments any    `json:"arguments"`
	}{name, arguments}
	var value toolResponse
	if err := s.sendTool(ctx, cost, params, &value); err != nil {
		return err
	}
	payload := value.Structured
	if len(payload) == 0 && len(value.Content) == 1 && value.Content[0].Type == "text" {
		payload = []byte(value.Content[0].Text)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil || fields == nil {
		return failure("invalid_response")
	}
	// Google documents {} for an empty list. An unrecognized nonempty
	// response could be schema drift and must not become a successful scan.
	if len(fields) != 0 {
		recognized := false
		for _, field := range knownFields {
			if fieldValue := fields[field]; len(fieldValue) > 0 && !bytes.Equal(fieldValue, []byte("null")) {
				recognized = true
			}
		}
		if !recognized {
			return failure("invalid_response")
		}
	}
	if err := json.Unmarshal(payload, result); err != nil {
		return failure("invalid_response")
	}
	return nil
}

func (s *session) sendTool(ctx context.Context, cost ToolCost, params any, value *toolResponse) error {
	for range 2 {
		err := s.sendInSession(ctx, cost, params, value)
		if !isAdapterError(err, codeSessionExpired) {
			return err
		}
		// Streamable HTTP uses an HTTP 404 with the negotiated session ID
		// to signal expiry. Every replacement tool request reserves again.
		s.id, s.version = "", ""
	}
	return failure("connection_failed")
}

func (s *session) sendInSession(ctx context.Context, cost ToolCost, params any, value *toolResponse) error {
	if s.version == "" {
		if err := s.start(ctx); err != nil {
			return err
		}
	}
	if err := s.client.reserve(ctx, cost); err != nil {
		return err
	}
	return s.exchange(ctx, "tools/call", params, value, cost.Tool)
}

func (s *session) exchange(ctx context.Context, method string, params, result any, tool string) error {
	message := request{JSONRPC: "2.0", Method: method, Params: params}
	if result != nil {
		s.sequence++
		message.ID = s.sequence
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return failure("invalid_response")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return failure("invalid_response")
	}
	// A tool reservation covers one POST. Do not let the HTTP transport
	// recreate the body and replay it on a failed connection.
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+s.client.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if s.version != "" {
		req.Header.Set("MCP-Protocol-Version", s.version)
	}
	if s.id != "" {
		req.Header.Set("Mcp-Session-Id", s.id)
	}
	signal := QuotaSignal{Tool: tool}
	if tool != "" {
		defer func() {
			for _, observe := range s.client.observers {
				if observe != nil {
					observe(ctx, signal)
				}
			}
		}()
	}
	resp, err := s.client.http.Do(req)
	if err != nil {
		return transportError(ctx, err)
	}
	defer resp.Body.Close()
	signal.Status = resp.StatusCode
	signal.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), s.client.now())
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if resp.StatusCode == http.StatusNotFound && s.id != "" {
			return failure(codeSessionExpired)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
		code := remoteFailure(resp.StatusCode, 0, string(body))
		signal.QuotaExceeded = code == CodeQuotaExceeded
		return transportFailure(code, signal, s.client.now())
	}
	if result == nil {
		if resp.StatusCode != http.StatusAccepted {
			return failure("invalid_response")
		}
		return nil
	}
	if method == "initialize" {
		s.id = resp.Header.Get("Mcp-Session-Id")
		if s.id != "" && !validVisibleASCII(s.id, 2048) {
			return failure("invalid_response")
		}
	}
	reply, err := readResponse(ctx, resp, message.ID)
	if err != nil {
		return err
	}
	if reply.Error != nil {
		code := remoteFailure(resp.StatusCode, reply.Error.Code, reply.Error.Message+" "+string(reply.Error.Data))
		signal.QuotaExceeded = code == CodeQuotaExceeded
		return transportFailure(code, signal, s.client.now())
	}
	if err := json.Unmarshal(reply.Result, result); err != nil {
		return failure("invalid_response")
	}
	if value, ok := result.(*toolResponse); ok && value.IsError {
		var description strings.Builder
		description.Write(value.Structured)
		for _, item := range value.Content {
			if item.Type == "text" {
				description.WriteByte(' ')
				description.WriteString(item.Text)
			}
		}
		code := remoteFailure(resp.StatusCode, 0, description.String())
		signal.QuotaExceeded = code == CodeQuotaExceeded
		return transportFailure(code, signal, s.client.now())
	}
	return nil
}

func validVisibleASCII(value string, max int) bool {
	if len(value) == 0 || len(value) > max {
		return false
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

func validToken(value string) bool { return validVisibleASCII(value, 16<<10) }

func readResponse(ctx context.Context, resp *http.Response, id int) (rpcResponse, error) {
	var value rpcResponse
	contentType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		return value, failure("invalid_response")
	}
	r := &io.LimitedReader{R: resp.Body, N: maxResponseBytes + 1}
	switch contentType {
	case "application/json":
		payload, err := io.ReadAll(r)
		if r.N == 0 {
			return value, failure("input_too_large")
		}
		if err != nil {
			return value, transportError(ctx, err)
		}
		value, err = parseResponse(payload, id)
		if err == nil && len(value.ID) == 0 {
			err = failure("invalid_response")
		}
		return value, err
	case "text/event-stream":
		return readEvents(ctx, r, id)
	default:
		return value, failure("invalid_response")
	}
}

func readEvents(ctx context.Context, r *io.LimitedReader, id int) (rpcResponse, error) {
	reader := bufio.NewReader(r)
	var event strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if r.N == 0 {
			return rpcResponse{}, failure("input_too_large")
		}
		if err != nil {
			return rpcResponse{}, transportError(ctx, err)
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if data, ok := strings.CutPrefix(line, "data:"); ok {
			event.WriteString(strings.TrimPrefix(data, " "))
			event.WriteByte('\n')
		}
		if line == "" && event.Len() > 0 {
			value, err := parseResponse([]byte(event.String()), id)
			if err != nil || len(value.ID) != 0 {
				return value, err
			}
			event.Reset()
		}
	}
}

func parseResponse(payload []byte, id int) (rpcResponse, error) {
	var value rpcResponse
	if err := json.Unmarshal(payload, &value); err != nil || value.JSONRPC != "2.0" {
		return rpcResponse{}, failure("invalid_response")
	}
	if len(value.ID) == 0 && strings.HasPrefix(value.Method, "notifications/") && len(value.Result) == 0 && value.Error == nil {
		return value, nil
	}
	if value.Method == "elicitation/create" {
		return rpcResponse{}, failure("authentication_failed")
	}
	if value.Method != "" || string(value.ID) != strconv.Itoa(id) || (len(value.Result) > 0) == (value.Error != nil) ||
		bytes.Equal(value.Result, []byte("null")) {
		return rpcResponse{}, failure("invalid_response")
	}
	return value, nil
}

func transportError(ctx context.Context, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var timeout interface{ Timeout() bool }
	if errors.As(cause, &timeout) && timeout.Timeout() {
		return failure("timeout")
	}
	return failure("connection_failed")
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(min(seconds, 7*24*60*60)) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return min(at.Sub(now), 7*24*time.Hour)
	}
	return 0
}

func remoteFailure(status, code int, description string) string {
	description = strings.ToLower(description)
	switch {
	case status == http.StatusTooManyRequests || code == 429 || code == 8 ||
		strings.Contains(description, "resource_exhausted") ||
		strings.Contains(description, "ratelimitexceeded") || strings.Contains(description, "quotaexceeded") ||
		strings.Contains(description, "quota exceeded") || strings.Contains(description, "rate limit exceeded"):
		return CodeQuotaExceeded
	case status == http.StatusUnauthorized || code == 401 || code == 16 || strings.Contains(description, "unauthenticated"):
		return "reauthorization_required"
	case status == http.StatusForbidden || code == 403 || code == 7 || strings.Contains(description, "permission_denied"):
		return "authentication_failed"
	case status == http.StatusNotFound || code == 404 || code == 5 || strings.Contains(description, "not_found"):
		return "source_missing"
	case status == http.StatusGone || (status == http.StatusBadRequest || code == -32602 || code == 3 || code == 0) &&
		(strings.Contains(description, "pagetoken") || strings.Contains(description, "page_token") || strings.Contains(description, "page token")):
		return codeInvalidPageToken
	case status >= 500 || status >= 300 && status < 400 || code == -32603:
		return "connection_failed"
	default:
		return "invalid_response"
	}
}

func transportFailure(code string, signal QuotaSignal, now time.Time) error {
	if code != CodeQuotaExceeded {
		return failure(code)
	}
	delay := signal.RetryAfter
	if delay <= 0 && signal.Status == http.StatusTooManyRequests {
		delay = time.Minute
	}
	if delay > 0 {
		return mailaccounts.AdapterError{Code: code, RetryAt: now.Add(delay)}
	}
	return failure(code)
}
