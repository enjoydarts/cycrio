package ai

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/enjoydarts/cycrio/internal/diagnostics"
	"github.com/enjoydarts/cycrio/internal/subscriptionprompts"
)

const (
	TypeSafeProvider = "typesafe"
	TypeSafeModelID  = "jev-1.14.0"

	typeSafeSystemOneURL = "https://api.typesafe.ai/v1/systemone"
	// TypeSafe caps the encoded body separately from model context (64k per
	// request and 32k per question). The service enforces exact token limits.
	typeSafeMaxRequestBytes = 32 << 20
)

func directTypeSafeHTTP(base http.Client) *http.Client {
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	if standard, ok := transport.(*http.Transport); ok {
		direct := standard.Clone()
		direct.Proxy = nil
		transport = direct
	}
	return &http.Client{Transport: transport, Timeout: base.Timeout, CheckRedirect: base.CheckRedirect}
}

func (c *Client) doTypeSafe(ctx context.Context, r Request, out Response) (Response, error) {
	if r.ModelID != TypeSafeModelID || r.Input.ClassificationCriteria != nil || strings.TrimSpace(r.Input.Instructions) == "" || !utf8.ValidString(r.Input.Instructions) || !utf8.ValidString(r.Input.Text) {
		return out, &Error{Code: "invalid_request"}
	}
	if err := ctx.Err(); err != nil {
		return out, typeSafeError(typeSafeTransportCode(ctx, err, "transport_error"), 0)
	}
	criteria := subscriptionprompts.ClassificationCriteria()
	body, err := json.Marshal(map[string]any{
		"model": TypeSafeModelID,
		"state": r.Input.Text,
		"questions": map[string]any{"classification": map[string]any{
			"type": "choice", "instructions": r.Input.Instructions, "criteria": criteria,
		}},
	})
	if err != nil {
		return out, &Error{Code: "invalid_request"}
	}
	if len(body) > typeSafeMaxRequestBytes {
		return out, &Error{Code: "typesafe_context_limit"}
	}
	m, status, headers, err := c.call(ctx, http.MethodPost, typeSafeSystemOneURL, body, TypeSafeProvider, r.Key, "", r)
	if err != nil {
		return out, err
	}
	out.ActualProvider = TypeSafeProvider
	usage, hasUsage := m["usage"]
	out.Usage = parseUsage(TypeSafeProvider, obj(usage))
	out.Usage.Present = hasUsage
	model, hasModel := m["model"]
	if model == TypeSafeModelID {
		out.ActualModelID = TypeSafeModelID
	}
	switch {
	case out.ActualModelID != "" || status != http.StatusOK && !hasModel:
		out.Cost = EstimateCost(TypeSafeProvider, r.Price, out.Usage)
	default:
		out.Cost = unknownCost("model_mismatch")
	}
	if status != http.StatusOK {
		failure := typeSafeError(typeSafeHTTPCode(status, m), status)
		if status == http.StatusTooManyRequests {
			failure.RetryAfter = typeSafeRetryAfter(headers.Get("Retry-After"))
		}
		return out, failure
	}
	if m["error"] != nil || m["detail"] != nil {
		return out, typeSafeError("provider_error", status)
	}
	if out.ActualModelID == "" {
		return out, typeSafeError("model_mismatch", status)
	}
	if !out.Usage.Valid {
		return out, typeSafeError("invalid_output", status)
	}
	out.Classification = typeSafeClassification(obj(m["answers"]), criteria)
	if out.Classification == nil {
		return out, typeSafeError("invalid_output", status)
	}
	return out, nil
}

func typeSafeClassification(answers map[string]any, criteria map[string]string) *Classification {
	answer := obj(answers["classification"])
	label := str(answer["choice"])
	confidence, conf := typeSafeProbability(answer["confidence"])
	probs := obj(answer["probabilities"])
	if len(answers) != 1 || str(answer["type"]) != "choice" || criteria[label] == "" || conf == nil || len(probs) != len(criteria) {
		return nil
	}
	var total, highest, selected big.Rat
	for name := range criteria {
		_, p := typeSafeProbability(probs[name])
		if p == nil {
			return nil
		}
		total.Add(&total, p)
		if p.Cmp(&highest) > 0 {
			highest.Set(p)
		}
		if name == label {
			selected.Set(p)
		}
	}
	deviation := total.Sub(&total, big.NewRat(1, 1))
	// Accept absolute rounding error of at most 0.000001.
	if deviation.Abs(deviation).Cmp(big.NewRat(1, 1_000_000)) > 0 || selected.Cmp(&highest) < 0 {
		return nil
	}
	if label == "not_related" && (selected.Cmp(big.NewRat(95, 100)) < 0 || conf.Cmp(big.NewRat(8, 10)) < 0) {
		label = "uncertain"
	}
	return &Classification{Label: label, Confidence: &confidence}
}

func typeSafeProbability(v any) (json.Number, *big.Rat) {
	n, ok := v.(json.Number)
	if !ok {
		return "", nil
	}
	p, valid := decimalRat(n.String())
	if !valid || p.Sign() < 0 || p.Cmp(big.NewRat(1, 1)) > 0 {
		return "", nil
	}
	return n, p
}

func typeSafeHTTPCode(status int, body map[string]any) string {
	switch status {
	case http.StatusBadRequest:
		const limit = "max_tokens_exceeded"
		detail := obj(body["detail"])
		if str(body["detail"]) == limit || str(detail["error_type"]) == limit || str(detail["type"]) == limit || str(detail["code"]) == limit {
			return "typesafe_context_limit"
		}
		return "typesafe_invalid_request"
	case http.StatusUnauthorized, http.StatusForbidden:
		return "typesafe_auth"
	case http.StatusPaymentRequired:
		return "typesafe_insufficient_balance"
	case http.StatusRequestEntityTooLarge:
		return "typesafe_context_limit"
	case http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return "typesafe_invalid_request"
	case http.StatusTooManyRequests:
		return "typesafe_rate_limited"
	}
	switch {
	case status >= 200 && status < 300:
		return "invalid_output"
	case status >= 300 && status < 400:
		return "typesafe_redirect"
	case status >= 500 && status < 600:
		return "typesafe_unavailable"
	default:
		return "provider_http"
	}
}

func typeSafeRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value != "" && strings.Trim(value, "0123456789") == "" {
		const maxDelay = time.Duration(1<<63 - 1)
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err != nil || seconds > uint64(maxDelay/time.Second) {
			return maxDelay
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		return max(time.Until(when), 0)
	}
	return 0
}

func typeSafeTransportCode(ctx context.Context, err error, fallback string) string {
	var networkError net.Error
	switch {
	case errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled):
		return "request_cancelled"
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded), errors.As(err, &networkError) && networkError.Timeout():
		return "typesafe_timeout"
	default:
		return fallback
	}
}

func typeSafeError(code string, status int) *Error {
	cause := failureDiagnostic(code, status, nil, nil, Request{Provider: TypeSafeProvider})
	return &Error{Code: code, HTTPStatus: status, cause: diagnostics.Wrap(cause, cause)}
}
