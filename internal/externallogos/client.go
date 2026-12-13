// Package externallogos retrieves logos from the Logo.dev server API.
package externallogos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/enjoydarts/cycrio/internal/subscriptions"
)

const (
	apiBaseURL         = "https://api.logo.dev"
	logoImageHost      = "img.logo.dev"
	maxImageBytes      = 256 << 10
	maxImageDimension  = 512
	maxAPIResponse     = 64 << 10
	maxCandidates      = 5
	maxSearchNameRunes = 120
	minSearchNameRunes = 2
	maxCacheEntries    = 256
)

var (
	ErrNotConfigured = errors.New("external logo provider is not configured")
	ErrInvalidDomain = errors.New("invalid domain")
	ErrInvalidSearch = errors.New("invalid search name")
	ErrNotFound      = errors.New("logo not found")
	ErrIndexing      = errors.New("logo provider is indexing the brand")
	ErrRateLimited   = errors.New("logo provider rate limit reached")
	ErrUnavailable   = errors.New("logo provider unavailable")
)

type SecretLoader func(context.Context) (string, error)

type Logo struct {
	Bytes       []byte
	ContentType string
	ETag        string
}

type Candidate struct {
	Name   string `json:"name"`
	Domain string `json:"domain"`
}

type Client struct {
	secret SecretLoader
	http   *http.Client
	now    func() time.Time

	mu      sync.Mutex
	cache   map[string]cacheEntry
	flights map[string]*flight
}

type cacheEntry struct {
	logo      Logo
	err       error
	expiresAt time.Time
}

type flight struct {
	done chan struct{}
	logo Logo
	err  error
}

type imageResponse struct {
	Data struct {
		URL  string `json:"url"`
		ETag string `json:"etag"`
	} `json:"data"`
}

type searchResponse struct {
	Data []struct {
		Name   string `json:"name"`
		Domain string `json:"domain"`
	} `json:"data"`
}

// NewClient creates a client that reads the provider key for every request.
func NewClient(loadSecret SecretLoader, httpClient *http.Client) *Client {
	client := &http.Client{Timeout: 20 * time.Second}
	if httpClient != nil {
		*client = *httpClient
		if client.Timeout <= 0 {
			client.Timeout = 20 * time.Second
		}
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{
		secret:  loadSecret,
		http:    client,
		now:     time.Now,
		cache:   make(map[string]cacheEntry),
		flights: make(map[string]*flight),
	}
}

// Lookup returns a cached provider result when available and deduplicates concurrent reads.
func (c *Client) Lookup(ctx context.Context, domain string) (Logo, error) {
	domain, err := normalizeDomain(domain)
	if err != nil {
		return Logo{}, err
	}
	c.mu.Lock()
	if cached, ok := c.cache[domain]; ok {
		if c.now().Before(cached.expiresAt) {
			c.mu.Unlock()
			return cloneLogo(cached.logo), cached.err
		}
		delete(c.cache, domain)
	}
	if current, ok := c.flights[domain]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return Logo{}, ctx.Err()
		case <-current.done:
			return cloneLogo(current.logo), current.err
		}
	}
	current := &flight{done: make(chan struct{})}
	c.flights[domain] = current
	c.mu.Unlock()

	current.logo, current.err = c.fetch(ctx, domain)
	c.mu.Lock()
	delete(c.flights, domain)
	if ttl := cacheTTL(current.err); ttl > 0 {
		c.store(domain, cacheEntry{
			logo:      cloneLogo(current.logo),
			err:       current.err,
			expiresAt: c.now().Add(ttl),
		})
	}
	close(current.done)
	c.mu.Unlock()
	return cloneLogo(current.logo), current.err
}

// Search returns at most five domain candidates. Provider logo URLs are discarded.
func (c *Client) Search(ctx context.Context, name string) ([]Candidate, error) {
	name = strings.TrimSpace(name)
	if !validSearchName(name) {
		return nil, ErrInvalidSearch
	}
	secret, err := c.loadSecret(ctx)
	if err != nil {
		return nil, err
	}
	endpoint, _ := url.Parse(apiBaseURL + "/v2/search")
	query := endpoint.Query()
	query.Set("q", name)
	query.Set("method", "match")
	query.Set("limit", fmt.Sprint(maxCandidates))
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	request.Header.Set("Authorization", "Bearer "+secret)
	request.Header.Set("Accept", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer response.Body.Close()
	if err := providerStatus(response.StatusCode); err != nil {
		return nil, err
	}
	payload, err := readBounded(response.Body, maxAPIResponse)
	if err != nil || !isJSON(response.Header.Get("Content-Type")) {
		return nil, ErrUnavailable
	}
	var decoded searchResponse
	if json.Unmarshal(payload, &decoded) != nil || len(decoded.Data) > maxCandidates {
		return nil, ErrUnavailable
	}
	candidates := make([]Candidate, 0, len(decoded.Data))
	for _, row := range decoded.Data {
		row.Name = strings.TrimSpace(row.Name)
		domain, normalizeErr := normalizeDomain(row.Domain)
		if !validSearchName(row.Name) || normalizeErr != nil {
			continue
		}
		candidates = append(candidates, Candidate{Name: row.Name, Domain: domain})
	}
	return candidates, nil
}

func (c *Client) fetch(ctx context.Context, domain string) (Logo, error) {
	secret, err := c.loadSecret(ctx)
	if err != nil {
		return Logo{}, err
	}
	endpoint, _ := url.Parse(apiBaseURL + "/v2/brands/logo")
	query := endpoint.Query()
	query.Set("domain", domain)
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return Logo{}, ErrUnavailable
	}
	request.Header.Set("Authorization", "Bearer "+secret)
	request.Header.Set("Accept", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return Logo{}, ErrUnavailable
	}
	defer response.Body.Close()
	if err := providerStatus(response.StatusCode); err != nil {
		return Logo{}, err
	}
	payload, err := readBounded(response.Body, maxAPIResponse)
	if err != nil || !isJSON(response.Header.Get("Content-Type")) {
		return Logo{}, ErrUnavailable
	}
	var decoded imageResponse
	if json.Unmarshal(payload, &decoded) != nil || decoded.Data.URL == "" || decoded.Data.ETag == "" {
		return Logo{}, ErrUnavailable
	}
	downloadURL, err := validateDownloadURL(decoded.Data.URL)
	if err != nil {
		return Logo{}, ErrUnavailable
	}
	query = downloadURL.Query()
	query.Set("format", "png")
	query.Set("size", "128")
	downloadURL.RawQuery = query.Encode()
	imageRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL.String(), nil)
	if err != nil {
		return Logo{}, ErrUnavailable
	}
	imageRequest.Header.Set("Accept", "image/png")
	imageResponse, err := c.http.Do(imageRequest)
	if err != nil {
		return Logo{}, ErrUnavailable
	}
	defer imageResponse.Body.Close()
	if imageResponse.StatusCode < http.StatusOK || imageResponse.StatusCode >= http.StatusMultipleChoices {
		return Logo{}, ErrUnavailable
	}
	contentType, err := imageContentType(imageResponse.Header.Get("Content-Type"))
	if err != nil {
		return Logo{}, ErrUnavailable
	}
	imageBytes, err := readBounded(imageResponse.Body, maxImageBytes)
	if err != nil || !validImage(imageBytes, contentType) {
		return Logo{}, ErrUnavailable
	}
	return Logo{Bytes: imageBytes, ContentType: contentType, ETag: decoded.Data.ETag}, nil
}

func (c *Client) loadSecret(ctx context.Context) (string, error) {
	if c.secret == nil {
		return "", ErrNotConfigured
	}
	secret, err := c.secret(ctx)
	if err != nil {
		if errors.Is(err, ErrNotConfigured) {
			return "", ErrNotConfigured
		}
		return "", ErrUnavailable
	}
	if strings.TrimSpace(secret) == "" {
		return "", ErrNotConfigured
	}
	return secret, nil
}

func providerStatus(status int) error {
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusAccepted:
		return ErrIndexing
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusPaymentRequired, http.StatusTooManyRequests:
		return ErrRateLimited
	default:
		return ErrUnavailable
	}
}

func normalizeDomain(domain string) (string, error) {
	normalized, err := subscriptions.NormalizeLogoDomain(&domain)
	if err != nil || normalized == nil {
		return "", ErrInvalidDomain
	}
	return *normalized, nil
}

func validateDownloadURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, ErrUnavailable
	}
	token := strings.TrimPrefix(parsed.Path, "/assets/")
	if parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), logoImageHost) || parsed.User != nil || parsed.Port() != "" || parsed.Fragment != "" || !strings.HasPrefix(parsed.Path, "/assets/") || len(token) < 8 || strings.ContainsAny(token, "/\\%") {
		return nil, ErrUnavailable
	}
	return parsed, nil
}

func validSearchName(name string) bool {
	if !utf8.ValidString(name) {
		return false
	}
	length := utf8.RuneCountInString(name)
	if length < minSearchNameRunes || length > maxSearchNameRunes {
		return false
	}
	for _, char := range name {
		if unicode.IsControl(char) {
			return false
		}
	}
	return true
}

func imageContentType(raw string) (string, error) {
	contentType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "", ErrUnavailable
	}
	switch strings.ToLower(contentType) {
	case "image/png":
		return strings.ToLower(contentType), nil
	default:
		return "", ErrUnavailable
	}
}

func validImage(payload []byte, contentType string) bool {
	if len(payload) < 12 {
		return false
	}
	configuration, format, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil {
		return false
	}
	return contentType == "image/png" && format == "png" && configuration.Width > 0 && configuration.Height > 0 && configuration.Width <= maxImageDimension && configuration.Height <= maxImageDimension
}

func readBounded(reader io.Reader, limit int64) ([]byte, error) {
	payload, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || int64(len(payload)) > limit {
		return nil, ErrUnavailable
	}
	return payload, nil
}

func isJSON(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == "application/json"
}

func cacheTTL(err error) time.Duration {
	switch {
	case err == nil:
		return 24 * time.Hour
	case errors.Is(err, ErrNotFound):
		return 15 * time.Minute
	case errors.Is(err, ErrIndexing):
		return 20 * time.Second
	case errors.Is(err, ErrRateLimited), errors.Is(err, ErrUnavailable):
		return 5 * time.Second
	default:
		return 0
	}
}

func (c *Client) store(domain string, value cacheEntry) {
	if len(c.cache) >= maxCacheEntries {
		var oldestDomain string
		var oldest time.Time
		for key, entry := range c.cache {
			if oldest.IsZero() || entry.expiresAt.Before(oldest) {
				oldestDomain, oldest = key, entry.expiresAt
			}
		}
		delete(c.cache, oldestDomain)
	}
	c.cache[domain] = value
}

func cloneLogo(logo Logo) Logo {
	return Logo{Bytes: bytes.Clone(logo.Bytes), ContentType: logo.ContentType, ETag: logo.ETag}
}
