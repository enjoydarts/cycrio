package modelcatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/enjoydarts/cycrio/internal/diagnostics"
)

const maxPageBytes = 8 << 20
const maxMetadataBytes = 16 << 10
const maxOpenRouterMetadataBytes = 64 << 10 // supported_voices can exceed the default record limit.

type Fetcher struct {
	client  *http.Client
	resolve CredentialResolver
}

func NewFetcher(transport http.RoundTripper, resolve CredentialResolver) *Fetcher {
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &Fetcher{client: &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, resolve: resolve}
}
func (f *Fetcher) Fetch(ctx context.Context, provider, workspaceID string) ([]CatalogEntry, error) {
	if !ValidProvider(provider) || !ValidWorkspace(provider, workspaceID) {
		return nil, ErrInvalid
	}
	var key []byte
	if provider != "openrouter" {
		if f.resolve == nil {
			return nil, ErrCredentialsRequired
		}
		var err error
		key, err = f.resolve(ctx, provider)
		defer clear(key)
		if errors.Is(err, ErrCredentialsRequired) || err == nil && len(key) == 0 {
			return nil, ErrCredentialsRequired
		}
		if err != nil {
			return nil, diagnostics.Wrap(ErrUnavailable, catalogCause(err, key))
		}
		if bytes.ContainsAny(key, "\r\n") {
			return nil, ErrCredentialsRequired
		}
	}
	endpoints := map[string]string{
		"openrouter":     "https://openrouter.ai/api/v1/models",
		"openai":         "https://api.openai.com/v1/models",
		"anthropic":      "https://api.anthropic.com/v1/models",
		"liquid":         "https://api.liquid.ai/decisions/v1/models",
		TypeSafeProvider: "https://api.typesafe.ai/v1/models",
	}
	entries := []CatalogEntry{}
	seen := map[string]bool{}
	cursors := map[string]bool{}
	cursor := ""
	for page := 0; page < 100; page++ {
		u, _ := url.Parse(endpoints[provider])
		q := u.Query()
		if provider == "openrouter" {
			q.Set("output_modalities", "all")
			q.Set("limit", "1000")
			q.Set("offset", strconv.Itoa(page*1000))
		}
		if provider == "anthropic" {
			q.Set("limit", "1000")
			if cursor != "" {
				q.Set("after_id", cursor)
			}
		}
		u.RawQuery = q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, diagnostics.Wrap(ErrUnavailable, catalogCause(err, key))
		}
		req.Header.Set("Accept", "application/json")
		if len(key) > 0 {
			req.Header.Set("Authorization", "Bearer "+string(key))
		}
		if provider == "anthropic" {
			req.Header.Set("anthropic-version", "2026-10-21")
			if workspaceID != "" {
				req.Header.Set("anthropic-workspace-id", workspaceID)
			}
		}
		resp, err := f.client.Do(req)
		if err != nil {
			return nil, diagnostics.Wrap(ErrUnavailable, catalogCause(err, key))
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
		resp.Body.Close()
		if readErr != nil {
			return nil, diagnostics.Wrap(ErrUnavailable, catalogCause(readErr, key))
		}
		if len(raw) > maxPageBytes {
			return nil, diagnostics.Wrap(ErrUnavailable, errors.New("catalog response exceeded size limit"))
		}
		if resp.StatusCode != 200 {
			return nil, diagnostics.Wrap(ErrUnavailable, catalogHTTPDiagnostic(raw, resp.StatusCode, resp.Header, key))
		}
		var diagnosticDocument map[string]json.RawMessage
		if json.Unmarshal(raw, &diagnosticDocument) == nil {
			if upstreamError, ok := diagnosticDocument["error"]; ok && string(bytes.TrimSpace(upstreamError)) != "null" {
				return nil, diagnostics.Wrap(ErrUnavailable, catalogHTTPDiagnostic(raw, resp.StatusCode, resp.Header, key))
			}
		}
		if len(key) > 0 && bytes.Contains(raw, key) {
			return nil, diagnostics.Wrap(ErrUnavailable, errors.New("catalog response contained a credential echo"))
		}
		if len(key) > 0 {
			var document any
			if decodeJSON(raw, &document) != nil {
				return nil, diagnostics.Wrap(ErrUnavailable, catalogDecodeFailure(raw, key))
			}
			if hasSecret(document, string(key)) {
				return nil, diagnostics.Wrap(ErrUnavailable, errors.New("catalog response contained a credential echo"))
			}
		}
		var envelope struct {
			Data    json.RawMessage `json:"data"`
			Models  json.RawMessage `json:"models"`
			HasMore *bool           `json:"has_more"`
			LastID  string          `json:"last_id"`
		}
		if decodeJSON(raw, &envelope) != nil {
			return nil, diagnostics.Wrap(ErrUnavailable, catalogDecodeFailure(raw, key))
		}
		if provider == "liquid" || provider == TypeSafeProvider {
			envelope.Data = envelope.Models
		}
		if len(envelope.Data) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Data), []byte("null")) {
			return nil, ErrUnavailable
		}
		var records []json.RawMessage
		if decodeJSON(envelope.Data, &records) != nil || records == nil || len(records) > 1000 {
			return nil, ErrUnavailable
		}
		for _, record := range records {
			entry, err := parseEntry(provider, record)
			if err != nil {
				return nil, diagnostics.Wrap(ErrUnavailable, catalogCause(err, key))
			}
			if seen[entry.Model.ModelID] {
				return nil, ErrUnavailable
			}
			seen[entry.Model.ModelID] = true
			entries = append(entries, entry)
			if len(entries) > 20000 {
				return nil, ErrUnavailable
			}
		}
		if provider == "openai" || provider == "liquid" || provider == TypeSafeProvider {
			return entries, nil
		}
		if provider == "openrouter" {
			if len(records) < 1000 {
				return entries, nil
			}
			continue
		}
		if envelope.HasMore == nil {
			return nil, ErrUnavailable
		}
		if !*envelope.HasMore {
			return entries, nil
		}
		if len(records) == 0 || envelope.LastID == "" || envelope.LastID != entries[len(entries)-1].Model.ModelID || cursors[envelope.LastID] {
			return nil, ErrUnavailable
		}
		cursor = envelope.LastID
		cursors[cursor] = true
	}
	return nil, ErrUnavailable
}
func ValidWorkspace(provider, id string) bool {
	if id == "" {
		return true
	}
	if provider != "anthropic" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
func validText(value string, max int) bool {
	if value == "" || len(value) > max {
		return false
	}
	for _, r := range value {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}
func parseEntry(provider string, raw json.RawMessage) (CatalogEntry, error) {
	maxRecordBytes := maxMetadataBytes
	if provider == "openrouter" {
		maxRecordBytes = maxOpenRouterMetadataBytes
	}
	if len(raw) > maxRecordBytes {
		return CatalogEntry{}, ErrInvalid
	}
	if provider == TypeSafeProvider {
		return parseTypeSafeEntry(raw)
	}
	var v struct {
		ID              string    `json:"id"`
		Name            string    `json:"name"`
		InputModalities *[]string `json:"input_modalities"`
		DisplayName     string    `json:"display_name"`
		CanonicalSlug   *string   `json:"canonical_slug"`
		ContextLength   *int64    `json:"context_length"`
		MaxInputTokens  *int64    `json:"max_input_tokens"`
		MaxTokens       *int64    `json:"max_tokens"`
		Architecture    *struct {
			Input  []string `json:"input_modalities"`
			Output []string `json:"output_modalities"`
		} `json:"architecture"`
		Parameters  *[]string `json:"supported_parameters"`
		TopProvider *struct {
			MaxCompletionTokens *int64 `json:"max_completion_tokens"`
		} `json:"top_provider"`
		Capabilities map[string]struct {
			Supported *bool `json:"supported"`
		} `json:"capabilities"`
		Pricing json.RawMessage `json:"pricing"`
	}
	if decodeJSON(raw, &v) != nil {
		return CatalogEntry{}, ErrInvalid
	}
	if provider == "liquid" {
		v.ID = v.Name
	}
	if !validText(v.ID, 256) {
		return CatalogEntry{}, ErrInvalid
	}
	for _, limit := range []*int64{v.ContextLength, v.MaxInputTokens, v.MaxTokens} {
		if limit != nil && *limit < 0 {
			return CatalogEntry{}, ErrInvalid
		}
	}
	m := Model{Provider: provider, ModelID: v.ID, DisplayName: v.ID, CanonicalSlug: v.CanonicalSlug, ContextLength: v.ContextLength, MaxInputTokens: v.MaxInputTokens, MaxOutputTokens: v.MaxTokens, RawMetadata: raw, Source: "api", Available: true, Enabled: true}
	if m.CanonicalSlug != nil && !validText(*m.CanonicalSlug, 512) {
		return CatalogEntry{}, ErrInvalid
	}
	if provider == "openrouter" {
		if v.Name != "" {
			m.DisplayName = v.Name
		}
		if v.Architecture != nil && v.Architecture.Input != nil {
			b := contains(v.Architecture.Input, "text")
			m.TextInput = &b
		}
		if v.Parameters != nil {
			b := contains(*v.Parameters, "structured_outputs")
			m.StructuredOutput = &b
		}
		if v.TopProvider != nil {
			m.MaxOutputTokens = v.TopProvider.MaxCompletionTokens
		}
	}
	if provider == "anthropic" {
		if v.DisplayName != "" {
			m.DisplayName = v.DisplayName
		}
		m.StructuredOutput = v.Capabilities["structured_outputs"].Supported
	}
	if provider == "liquid" && v.InputModalities != nil {
		b := contains(*v.InputModalities, "text")
		m.TextInput = &b
	}
	if !validText(m.DisplayName, 512) || m.MaxOutputTokens != nil && *m.MaxOutputTokens < 0 {
		return CatalogEntry{}, ErrInvalid
	}
	entry := CatalogEntry{Model: m}
	if provider == "liquid" {
		entry.ReferencePrice = liquidReferencePrice(v.ID)
	}
	if provider == "openrouter" && len(v.Pricing) > 0 && !bytes.Equal(bytes.TrimSpace(v.Pricing), []byte("null")) {
		if len(v.Pricing) > maxMetadataBytes {
			return CatalogEntry{}, ErrInvalid
		}
		p, err := ParseOpenRouterPricing(v.Pricing)
		if err != nil {
			return CatalogEntry{}, err
		}
		p.SourceURL = "https://openrouter.ai/api/v1/models"
		entry.Price = &p
	}
	return entry, nil
}

func liquidReferencePrice(id string) *Price {
	var inputPerMillion string
	switch id {
	case "d1.2":
		inputPerMillion = "0.02"
	case "d1.2-ultra":
		inputPerMillion = "0.042"
	default:
		return nil
	}
	input, _ := PerMillion(inputPerMillion)
	return &Price{
		Currency: "USD",
		Rates: map[string]Rate{
			"input":  {Amount: input, Unit: "USD/token"},
			"output": {Amount: "0", Unit: "USD/token"},
		},
		RawPricing: json.RawMessage(`{"input_per_million":"` + inputPerMillion + `","output_per_million":"0"}`),
		SourceURL:  "https://www.liquid.ai/blog/d1-2",
	}
}

func parseTypeSafeEntry(raw json.RawMessage) (CatalogEntry, error) {
	var data struct {
		Name        string  `json:"name"`
		Description *string `json:"description"`
		ReleaseDate string  `json:"release_date"`
	}
	if decodeJSON(raw, &data) != nil || !validText(data.Name, 256) || strings.TrimSpace(data.Name) != data.Name || data.Description == nil || strings.ContainsRune(*data.Description, 0) {
		return CatalogEntry{}, ErrInvalid
	}
	if _, err := time.Parse(time.DateOnly, data.ReleaseDate); err != nil {
		return CatalogEntry{}, ErrInvalid
	}
	metadata, err := json.Marshal(data)
	if err != nil {
		return CatalogEntry{}, ErrInvalid
	}
	structuredOutput := false
	model := Model{Provider: TypeSafeProvider, ModelID: data.Name, DisplayName: data.Name, StructuredOutput: &structuredOutput, RawMetadata: metadata, Source: "api", Available: true, Enabled: true}
	if data.Name == TypeSafeModelID {
		textInput, contextLength := true, int64(64000)
		model.DisplayName = "Jev 1.14"
		model.TextInput = &textInput
		model.ContextLength = &contextLength
	}
	return CatalogEntry{Model: model}, nil
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
func hasSecret(value any, secret string) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(v, secret)
	case map[string]any:
		for k, item := range v {
			if strings.Contains(k, secret) || hasSecret(item, secret) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if hasSecret(item, secret) {
				return true
			}
		}
	}
	return false
}
