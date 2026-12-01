// Package gmailmcp implements read-only access to Google's official Gmail MCP server.
package gmailmcp

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/enjoydarts/cycrio/internal/apimail"
	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/enjoydarts/cycrio/internal/mailcontent"
	"github.com/enjoydarts/cycrio/internal/mailsync"
)

const (
	endpoint           = "https://gmailmcp.googleapis.com/mcp/v1"
	operationTimeout   = 30 * time.Second
	CodeQuotaExceeded  = "gmail_mcp_quota_exceeded"
	CodeResyncRequired = "gmail_mcp_resync_required"
	CodeContentOmitted = "gmail_mcp_content_omitted"
)

// ToolCost is Google's documented Standard daily request cost and per-minute
// query cost. Reservation happens once before every outbound tools/call.
type ToolCost struct {
	Tool        string
	DailyUnits  int
	MinuteUnits int
}

type ReserveQuota func(context.Context, ToolCost) error

// QuotaSignal contains only transport status and provider retry information.
// Status is zero if the transport failed before receiving HTTP headers.
type QuotaSignal struct {
	Tool          string
	Status        int
	RetryAfter    time.Duration
	QuotaExceeded bool
}

type Client struct {
	token     string
	http      *http.Client
	reserve   ReserveQuota
	observers []func(context.Context, QuotaSignal)
	now       func() time.Time
}

var (
	_ mailaccounts.Checker      = (*Client)(nil)
	_ mailcontent.Reader        = (*Client)(nil)
	_ mailcontent.MessageReader = (*Client)(nil)
)

// NewClient binds the access token to the fixed Google endpoint. The client
// uses no cookie jar or redirects and does not retain sessions across operations.
func NewClient(accessToken string, httpClient *http.Client, reserve ReserveQuota, observe ...func(context.Context, QuotaSignal)) *Client {
	var h http.Client
	if httpClient != nil {
		h = *httpClient
	}
	h.Jar = nil
	h.Timeout = operationTimeout
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{token: accessToken, http: &h, reserve: reserve, observers: append([]func(context.Context, QuotaSignal){}, observe...), now: time.Now}
}

func failure(code string) error { return mailaccounts.AdapterError{Code: code} }

func isAdapterError(err error, code string) bool {
	var adapter mailaccounts.AdapterError
	return errors.As(err, &adapter) && adapter.Code == code
}

func (c *Client) Check(ctx context.Context, _ string, _ []byte) ([]mailaccounts.RemoteFolder, error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	s := session{client: c}
	var labels struct {
		Labels []struct {
			ID   string `json:"labelId"`
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := s.callTool(ctx, "list_labels", struct{}{}, &labels, "labels"); err != nil {
		return nil, err
	}
	if len(labels.Labels) > 1000 {
		return nil, failure("folder_limit")
	}
	out := make([]mailaccounts.RemoteFolder, 0, len(labels.Labels))
	seen := make(map[string]bool, len(labels.Labels))
	for _, label := range labels.Labels {
		if !mailsync.ValidRemoteID(label.ID) || seen[label.ID] {
			return nil, failure("invalid_response")
		}
		seen[label.ID] = true
		out = append(out, mailaccounts.RemoteFolder{Name: label.ID, DisplayName: label.Name, Selectable: supportedLabel(label.ID)})
	}
	return out, nil
}

func supportedLabel(id string) bool { return id != "DRAFT" && id != "SPAM" }

type messageData struct {
	ID           string   `json:"id"`
	ThreadID     string   `json:"threadId"`
	Labels       []string `json:"labelIds"`
	InternalDate *string  `json:"internalDate"`
	Raw          string   `json:"raw"`
}

func allowedMessage(labels []string, allowed map[string]bool) (bool, error) {
	if labels == nil {
		return false, failure(CodeContentOmitted)
	}
	if len(labels) > 1000 {
		return false, failure("invalid_response")
	}
	member, supported := false, true
	for _, label := range labels {
		if !mailsync.ValidRemoteID(label) {
			return false, failure("invalid_response")
		}
		member = member || allowed[label]
		supported = supported && supportedLabel(label)
	}
	return member && supported, nil
}

func receipt(ms *string) (*time.Time, error) {
	if ms == nil {
		return nil, failure("invalid_response")
	}
	epoch, err := strconv.ParseUint(*ms, 10, 64)
	if err != nil || epoch > 253402300799999 {
		return nil, failure("invalid_response")
	}
	at := time.UnixMilli(int64(epoch)).UTC()
	return &at, nil
}

type messageRequest struct {
	ID     string `json:"messageId"`
	Format string `json:"messageFormat"`
}

func (c *Client) ReadText(ctx context.Context, login string, credential []byte, source mailcontent.Source) ([]byte, error) {
	msg, err := c.ReadMessage(ctx, login, credential, source)
	return msg.Text, err
}

func (c *Client) ReadMessage(ctx context.Context, _ string, _ []byte, source mailcontent.Source) (mailcontent.Message, error) {
	if !mailsync.ValidRemoteID(source.RemoteID) || !mailsync.ValidRemoteID(source.Folder) {
		return mailcontent.Message{}, failure("source_missing")
	}
	folders := source.AllowedFolders
	if len(folders) == 0 {
		folders = []string{source.Folder}
	}
	if len(folders) > 1000 {
		return mailcontent.Message{}, failure("invalid_response")
	}
	allowed := make(map[string]bool, len(folders))
	for _, folder := range folders {
		if !mailsync.ValidRemoteID(folder) {
			return mailcontent.Message{}, failure("invalid_response")
		}
		allowed[folder] = supportedLabel(folder)
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	s := session{client: c}
	var data messageData
	if err := s.callTool(ctx, "get_message", messageRequest{source.RemoteID, "RAW"}, &data, "id"); err != nil {
		return mailcontent.Message{}, err
	}
	if data.ID != source.RemoteID {
		return mailcontent.Message{}, failure("invalid_response")
	}
	member, err := allowedMessage(data.Labels, allowed)
	if err != nil {
		return mailcontent.Message{}, err
	}
	if !member {
		return mailcontent.Message{}, failure("source_missing")
	}
	receivedAt, err := receipt(data.InternalDate)
	if err != nil {
		return mailcontent.Message{}, err
	}
	msg := mailcontent.Message{ReceivedAt: receivedAt}
	raw, err := decodeMIME(data.Raw)
	if err != nil {
		return msg, err
	}
	defer clear(raw)
	msg.Text, err = apimail.NormalizeMIME(raw, source)
	return msg, err
}

func decodeMIME(value string) ([]byte, error) {
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return nil, failure("invalid_response")
	}
	encoding := base64.RawURLEncoding
	if strings.ContainsAny(value, "+/") {
		encoding = base64.RawStdEncoding
	}
	if strings.HasSuffix(value, "=") {
		encoding = encoding.WithPadding(base64.StdPadding)
	}
	if len(value) > base64.StdEncoding.EncodedLen(mailcontent.MaxWireBytes) {
		return nil, failure("input_too_large")
	}
	raw, err := encoding.Strict().DecodeString(value)
	if err != nil {
		clear(raw)
		return nil, failure("invalid_response")
	}
	return raw, nil
}
