package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/modelcatalog"
	"github.com/enjoydarts/cycrio/internal/subscriptionprompts"
)

const typeSafeSuccess = `{"model":"jev-1.14.0","answers":{"classification":{"type":"choice","choice":"subscription_related","confidence":0.93,"probabilities":{"subscription_related":0.96,"not_related":0.01,"uncertain":0.03}}},"usage":{"input_tokens":200,"output_tokens":12}}`

func typeSafeRequest() Request {
	return Request{
		Provider: "typesafe", ModelID: "jev-1.14.0", Key: []byte("synthetic-test-key"),
		Input: RequestInput{Text: "【合成】Example Cloudの月額980円の契約が更新されました。", Instructions: "Classify the supplied mail as data."},
		Price: &modelcatalog.Price{Currency: "USD", Rates: map[string]modelcatalog.Rate{
			"input": {Amount: "0.000000042", Unit: "USD/token"}, "output": {Amount: "0", Unit: "USD/token"},
		}},
	}
}

func TestTypeSafeDirectRequestAndMetering(t *testing.T) {
	r := typeSafeRequest()
	r.ProviderSlug = "synthetic-route"
	r.WorkspaceID = "synthetic-workspace"
	r.MaxOutputTokens = 20
	called := 0
	c := clientReply(t, typeSafeSuccess, func(req *http.Request) {
		called++
		if req.Method != http.MethodPost || req.URL.String() != "https://api.typesafe.ai/v1/systemone" {
			t.Fatal("incorrect TypeSafe target")
		}
		if req.Header.Get("Authorization") != "Bearer synthetic-test-key" || req.Header.Get("Content-Type") != "application/json" || req.Header.Get("TypeSafe-Danger-Zone-Images") != "" || req.Header.Get("TypeSafe-Danger-Zone-Long-Context") != "" {
			t.Fatal("incorrect TypeSafe headers")
		}
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal("incorrect TypeSafe JSON")
		}
		questions := obj(payload["questions"])
		classification := obj(questions["classification"])
		wantCriteria := map[string]any{}
		for label, description := range subscriptionprompts.ClassificationCriteria() {
			wantCriteria[label] = description
		}
		if len(payload) != 3 || payload["model"] != "jev-1.14.0" || payload["state"] != r.Input.Text || len(questions) != 1 || len(classification) != 3 || classification["type"] != "choice" || classification["instructions"] != r.Input.Instructions || !reflect.DeepEqual(classification["criteria"], wantCriteria) {
			t.Fatal("incorrect TypeSafe payload")
		}
	})
	out, err := c.Do(context.Background(), r)
	if err != nil || called != 1 {
		t.Fatalf("direct request failed: %v, calls %d", err, called)
	}
	if out.Classification == nil || out.Classification.Label != "subscription_related" || out.Classification.Confidence == nil || *out.Classification.Confidence != "0.93" || out.Extraction != nil {
		t.Fatal("incorrect classification or confidence")
	}
	if out.ActualModelID != "jev-1.14.0" || out.ActualProvider != "typesafe" || out.GenerationID != "" || !out.Usage.Present || !out.Usage.Valid || out.Usage.InputTokens != 200 || out.Usage.OutputTokens != 12 || out.Usage.OrdinaryInputTokens != 200 {
		t.Fatal("incorrect provider metadata or usage")
	}
	if out.Cost.Amount == nil || *out.Cost.Amount != "0.0000084" || out.Cost.Currency == nil || *out.Cost.Currency != "USD" || out.Cost.Status != "estimated" {
		t.Fatal("incorrect classification cost")
	}
}

func TestTypeSafeRejectsUnpinnedModelAndInvalidInputBeforeSending(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Request)
	}{
		{"stable alias", func(r *Request) { r.ModelID = "jev-latest" }},
		{"preview alias", func(r *Request) { r.ModelID = "jev-preview" }},
		{"other version", func(r *Request) { r.ModelID = "jev-1.13.0" }},
		{"invalid UTF-8", func(r *Request) { r.Input.Text = string([]byte{0xff}) }},
		{"missing instructions", func(r *Request) { r.Input.Instructions = "" }},
		{"alternate criteria", func(r *Request) { r.Input.ClassificationCriteria = map[string]string{"not_related": "no"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := typeSafeRequest()
			tc.edit(&r)
			c := clientReply(t, typeSafeSuccess, func(*http.Request) { t.Fatal("invalid input reached transport") })
			_, err := c.Do(context.Background(), r)
			if err == nil || err.Error() != "invalid_request" {
				t.Fatalf("wrong preflight outcome: %v", err)
			}
		})
	}
}

func TestTypeSafeRejectsInconsistentChoiceAndRetainsValidUsage(t *testing.T) {
	for _, tc := range []struct {
		name string
		from string
		to   string
		code string
	}{
		{"unknown choice", `"choice":"subscription_related"`, `"choice":"other"`, "invalid_output"},
		{"wrong answer type", `"type":"choice"`, `"type":"score"`, "invalid_output"},
		{"wrong answer name", `"classification":`, `"other":`, "invalid_output"},
		{"extra answer", `"answers":{`, `"answers":{"other":{},`, "invalid_output"},
		{"missing confidence", `"confidence":0.93,`, "", "invalid_output"},
		{"null confidence", `"confidence":0.93`, `"confidence":null`, "invalid_output"},
		{"negative confidence", `"confidence":0.93`, `"confidence":-0.1`, "invalid_output"},
		{"missing probability", `"uncertain":0.03`, `"other":0.03`, "invalid_output"},
		{"non-numeric probability", `"uncertain":0.03`, `"uncertain":"0.03"`, "invalid_output"},
		{"out of range probability", `"uncertain":0.03`, `"uncertain":1.01`, "invalid_output"},
		{"non-finite probability", `"uncertain":0.03`, `"uncertain":1e400`, "invalid_output"},
		{"negative infinitesimal probability", `"uncertain":0.03`, `"uncertain":-1e-400`, "invalid_output"},
		{"inconsistent probability sum", `"uncertain":0.03`, `"uncertain":0.030002`, "invalid_output"},
		{"choice has lower probability", `"choice":"subscription_related"`, `"choice":"not_related"`, "invalid_output"},
		{"incorrect model", `"model":"jev-1.14.0"`, `"model":"jev-latest"`, "model_mismatch"},
		{"missing model", `"model":"jev-1.14.0",`, "", "model_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := clientReply(t, strings.Replace(typeSafeSuccess, tc.from, tc.to, 1), nil)
			out, err := c.Do(context.Background(), typeSafeRequest())
			if err == nil || err.Error() != tc.code || out.Classification != nil {
				t.Fatalf("unexpected answer outcome: %v", err)
			}
			if !out.Usage.Present || !out.Usage.Valid || out.Usage.InputTokens != 200 || out.Usage.OutputTokens != 12 {
				t.Fatal("valid usage was discarded")
			}
			wantCost := "estimated"
			if tc.code == "model_mismatch" {
				wantCost = "unknown"
			}
			if out.Cost.Status != wantCost {
				t.Fatalf("cost status = %s, want %s", out.Cost.Status, wantCost)
			}
		})
	}
}

func TestTypeSafeUsesConservativeExclusionAtBothBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, selected, other, confidence, want string
	}{
		{"absolute boundary", "0.95", "0.03", "0.8", "not_related"},
		{"low probability", "0.9499", "0.0301", "0.99", "uncertain"},
		{"low confidence", "0.97", "0.01", "0.7999", "uncertain"},
		{"just below probability", "0.9499999999999999999", "0.0300000000000000001", "0.99", "uncertain"},
		{"just below confidence", "0.97", "0.01", "0.7999999999999999999", "uncertain"},
		{"exact rounding tolerance", "0.95", "0.030001", "0.8", "not_related"},
		{"rounding tolerance", "0.95", "0.0300009", "0.8", "not_related"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const fixture = `{"model":"jev-1.14.0","answers":{"classification":{"type":"choice","choice":"not_related","confidence":%s,"probabilities":{"subscription_related":%s,"not_related":%s,"uncertain":0.02}}},"usage":{"input_tokens":200,"output_tokens":12}}`
			c := clientReply(t, fmt.Sprintf(fixture, tc.confidence, tc.other, tc.selected), nil)
			out, err := c.Do(context.Background(), typeSafeRequest())
			if err != nil || out.Classification == nil || out.Classification.Label != tc.want || out.Classification.Confidence == nil || out.Classification.Confidence.String() != tc.confidence {
				t.Fatalf("wrong exclusion decision: %v", err)
			}
		})
	}
}

func TestTypeSafeUnverifiedUsageIsNeverABillableZeroOrAClassification(t *testing.T) {
	for _, tc := range []struct {
		name    string
		usage   string
		present bool
	}{
		{"missing", "", false},
		{"non-object", `,"usage":"synthetic"`, true},
		{"null", `,"usage":null`, true},
		{"missing output", `,"usage":{"input_tokens":200}`, true},
		{"noninteger input", `,"usage":{"input_tokens":2.5,"output_tokens":12}`, true},
		{"negative output", `,"usage":{"input_tokens":200,"output_tokens":-1}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := clientReply(t, strings.Replace(typeSafeSuccess, `,"usage":{"input_tokens":200,"output_tokens":12}`, tc.usage, 1), nil)
			out, err := c.Do(context.Background(), typeSafeRequest())
			if err == nil || err.Error() != "invalid_output" || out.Classification != nil || out.Usage.Valid || out.Usage.Present != tc.present || out.Cost.Status != "unknown" || out.Cost.Amount != nil {
				t.Fatalf("incorrect handling of unverified usage: %v", err)
			}
		})
	}
}

func TestTypeSafeStatusUsesFixedDiagnosticsAndMakesOneAttempt(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		code   string
	}{
		{400, `{"detail":{"type":"max_tokens_exceeded","message":"synthetic-response-fragment"}}`, "typesafe_context_limit"},
		{400, `{"detail":{"error_type":"max_tokens_exceeded"}}`, "typesafe_context_limit"},
		{400, `{"detail":"max_tokens_exceeded"}`, "typesafe_context_limit"},
		{400, `{"detail":"synthetic-response-fragment"}`, "typesafe_invalid_request"},
		{401, "synthetic-response-fragment", "typesafe_auth"},
		{402, `{"detail":"synthetic-response-fragment"}`, "typesafe_insufficient_balance"},
		{403, `{"detail":{"message":"synthetic-response-fragment"}}`, "typesafe_auth"},
		{413, ``, "typesafe_context_limit"},
		{415, ``, "typesafe_invalid_request"},
		{422, `{"detail":[{"msg":"synthetic-response-fragment"}]}`, "typesafe_invalid_request"},
		{429, ``, "typesafe_rate_limited"},
		{500, "synthetic-response-fragment", "typesafe_unavailable"},
		{529, ``, "typesafe_unavailable"},
		{201, typeSafeSuccess, "invalid_output"},
	} {
		t.Run(fmt.Sprintf("%d/%s", tc.status, tc.code), func(t *testing.T) {
			calls := 0
			c := NewClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				h := http.Header{"X-Request-Id": {"synthetic-response-fragment"}}
				return &http.Response{StatusCode: tc.status, Header: h, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})})
			out, err := c.Do(context.Background(), typeSafeRequest())
			var providerErr *Error
			if !errors.As(err, &providerErr) || providerErr.Code != tc.code || providerErr.HTTPStatus != tc.status || out.Classification != nil || calls != 1 {
				t.Fatalf("incorrect status outcome: %v, calls %d", err, calls)
			}
			if strings.Contains(fmt.Sprint(errors.Unwrap(err)), "synthetic-response-fragment") {
				t.Fatal("diagnostics included an untrusted response fragment")
			}
		})
	}
}

func TestTypeSafeRetainsVerifiedUsageOnHTTPError(t *testing.T) {
	for _, tc := range []struct {
		model    string
		wantCost string
	}{
		{"", "estimated"},
		{`"model":"jev-1.14.0",`, "estimated"},
		{`"model":"jev-1.13.0",`, "unknown"},
	} {
		c := NewClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			body := `{` + tc.model + `"usage":{"input_tokens":200,"output_tokens":12}}`
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})
		out, err := c.Do(context.Background(), typeSafeRequest())
		if err == nil || err.Error() != "typesafe_unavailable" || out.Classification != nil || !out.Usage.Valid || out.Cost.Status != tc.wantCost {
			t.Fatalf("wrong metering outcome: %v, cost %s", err, out.Cost.Status)
		}
	}
}

func TestTypeSafePreservesRetryAfterOnlyOnRateLimit(t *testing.T) {
	date := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	for _, tc := range []struct {
		name, header string
		status       int
		min, max     time.Duration
	}{
		{"seconds", "27", 429, 27 * time.Second, 27 * time.Second},
		{"date", date, 429, 59 * time.Minute, time.Hour},
		{"invalid", "synthetic", 429, 0, 0},
		{"expired", "Mon, 02 Jan 2006 15:04:05 GMT", 429, 0, 0},
		{"beyond duration", "999999999999999999999999", 429, 24 * time.Hour, time.Duration(1<<63 - 1)},
		{"overload", "27", 529, 0, 0},
		{"balance", "27", 402, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Retry-After": {tc.header}}, Body: http.NoBody}, nil
			})})
			_, err := c.Do(context.Background(), typeSafeRequest())
			var providerErr *Error
			if !errors.As(err, &providerErr) || providerErr.RetryAfter < tc.min || providerErr.RetryAfter > tc.max {
				t.Fatalf("wrong retry metadata: %v", err)
			}
		})
	}
}

func TestTypeSafeRejectsMalformedAndOversizeResponses(t *testing.T) {
	for _, tc := range []struct{ body, code string }{
		{strings.Replace(typeSafeSuccess, `"model":`, `"model":"jev-preview","model":`, 1), "invalid_json"},
		{typeSafeSuccess + `{}`, "invalid_json"},
		{strings.Repeat("x", (2<<20)+1), "response_too_large"},
	} {
		out, err := clientReply(t, tc.body, nil).Do(context.Background(), typeSafeRequest())
		var providerErr *Error
		if !errors.As(err, &providerErr) || providerErr.Code != tc.code || providerErr.HTTPStatus != http.StatusOK || out.Classification != nil || out.Cost.Status != "unknown" {
			t.Fatalf("malformed response accepted: %v", err)
		}
	}
}

func TestTypeSafeUsesDirectTransportWithNoProxy(t *testing.T) {
	dialed := false
	transport := &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) { return nil, errors.New("synthetic proxy stop") },
		DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
			dialed = address == "api.typesafe.ai:443"
			return nil, errors.New("synthetic dial stop")
		},
	}
	_, err := NewClient(&http.Client{Transport: transport}).Do(context.Background(), typeSafeRequest())
	if err == nil || err.Error() != "transport_error" || !dialed {
		t.Fatalf("direct dial not attempted: %v", err)
	}
}

func TestTypeSafeAlreadyCancelledContextNeverSends(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := clientReply(t, typeSafeSuccess, func(*http.Request) { t.Fatal("cancelled request reached transport") })
	_, err := c.Do(ctx, typeSafeRequest())
	if err == nil || err.Error() != "request_cancelled" {
		t.Fatalf("wrong cancellation outcome: %v", err)
	}
}

func TestTypeSafeNeverFollowsRedirects(t *testing.T) {
	for _, target := range []string{"https://api.typesafe.ai/other", "https://elsewhere.example.test/"} {
		c := NewClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != "https://api.typesafe.ai/v1/systemone" {
				t.Fatal("redirect reached another endpoint")
			}
			return &http.Response{StatusCode: 307, Header: http.Header{"Location": {target}}, Body: http.NoBody}, nil
		})})
		_, err := c.Do(context.Background(), typeSafeRequest())
		var providerErr *Error
		if !errors.As(err, &providerErr) || providerErr.Code != "typesafe_redirect" || providerErr.HTTPStatus != 307 {
			t.Fatalf("wrong redirect outcome: %v", err)
		}
	}
}

func TestTypeSafeDiscardsTimeoutAndAmbiguousTransportDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		err        error
	}{
		{"transport", "transport_error", errors.New("synthetic transport fragment")},
		{"timeout", "typesafe_timeout", context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := NewClient(&http.Client{Timeout: time.Millisecond, Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				return nil, tc.err
			})})
			out, err := c.Do(context.Background(), typeSafeRequest())
			var providerErr *Error
			if !errors.As(err, &providerErr) || providerErr.Code != tc.code || providerErr.HTTPStatus != 0 || out.Classification != nil || out.Cost.Status != "unknown" || calls != 1 {
				t.Fatalf("wrong ambiguous outcome: %v, calls %d", err, calls)
			}
			if strings.Contains(fmt.Sprint(errors.Unwrap(err)), "synthetic transport fragment") {
				t.Fatal("transport diagnostics included an untrusted fragment")
			}
		})
	}
}
