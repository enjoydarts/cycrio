package externallogos

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/n6sAAAAASUVORK5CYII="

type rewriteTransport struct {
	base      *url.URL
	transport http.RoundTripper
}

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.Header.Set("X-Test-Original-Host", req.URL.Host)
	copy.URL.Scheme = r.base.Scheme
	copy.URL.Host = r.base.Host
	copy.Host = r.base.Host
	return r.transport.RoundTrip(copy)
}

func originalHost(r *http.Request) string {
	return r.Header.Get("X-Test-Original-Host")
}

func testClient(t *testing.T, handler http.Handler, secret func(context.Context) (string, error)) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{
		Transport:     rewriteTransport{base: base, transport: http.DefaultTransport},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return NewClient(secret, httpClient)
}

func validLogoHandler(t *testing.T, count *atomic.Int32) http.Handler {
	t.Helper()
	png, err := base64.StdEncoding.DecodeString(tinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if originalHost(r) != "api.logo.dev" || r.URL.Path != "/v2/brands/logo" {
			if originalHost(r) != "img.logo.dev" || r.URL.Path != "/assets/signed-token" {
				http.NotFound(w, r)
				return
			}
			if r.Header.Get("Authorization") != "" {
				t.Error("authorization header forwarded to image host")
			}
			if r.URL.Query().Get("format") != "png" || r.URL.Query().Get("size") != "128" {
				t.Errorf("image parameters = %v", r.URL.Query())
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
			return
		}
		if r.Header.Get("Authorization") != "Bearer logo-secret" {
			t.Errorf("api authorization = %q", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("domain") != "example.com" {
			t.Errorf("domain = %q", r.URL.Query().Get("domain"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"url":"https://img.logo.dev/assets/signed-token","etag":"etag-1"}}`)
	})
}

func TestLookupDownloadsAndCachesValidatedLogo(t *testing.T) {
	var requests atomic.Int32
	client := testClient(t, validLogoHandler(t, &requests), func(context.Context) (string, error) {
		return "logo-secret", nil
	})

	first, err := client.Lookup(context.Background(), "Example.com.")
	if err != nil {
		t.Fatal(err)
	}
	second, err := client.Lookup(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if first.ContentType != "image/png" || first.ETag != "etag-1" || len(first.Bytes) == 0 {
		t.Fatalf("logo = %#v", first)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want one API call and one download", requests.Load())
	}
	if string(first.Bytes) != string(second.Bytes) {
		t.Fatal("cached logo differs")
	}
	first.Bytes[0] ^= 0xff
	if second.Bytes[0] == first.Bytes[0] {
		t.Fatal("caller mutation changed cached bytes")
	}
}

func TestLookupRejectsUntrustedDomainsBeforeRequest(t *testing.T) {
	var requests atomic.Int32
	client := testClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}), func(context.Context) (string, error) { return "logo-secret", nil })
	for _, domain := range []string{"https://example.com", "localhost", "127.0.0.1", "example.com/path", "example.com:443", "user@example.com", "example.test"} {
		if _, err := client.Lookup(context.Background(), domain); !errors.Is(err, ErrInvalidDomain) {
			t.Errorf("Lookup(%q) error = %v", domain, err)
		}
	}
	if requests.Load() != 0 {
		t.Fatalf("made %d requests for invalid domains", requests.Load())
	}
}

func TestLookupUsesSharedPublicDomainCanonicalization(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if originalHost(r) != "api.logo.dev" || r.URL.Query().Get("domain") != "xn--bcher-kva.de" {
			t.Errorf("provider domain = %q", r.URL.Query().Get("domain"))
		}
		w.WriteHeader(http.StatusNotFound)
	}), func(context.Context) (string, error) { return "logo-secret", nil })
	if _, err := client.Lookup(context.Background(), " BÜCHER.DE. "); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Lookup error = %v, want not found", err)
	}
}

func TestLookupMapsProviderStatuses(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{{http.StatusNotFound, ErrNotFound}, {http.StatusAccepted, ErrIndexing}, {http.StatusTooManyRequests, ErrRateLimited}, {http.StatusBadGateway, ErrUnavailable}} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}), func(context.Context) (string, error) { return "logo-secret", nil })
			if _, err := client.Lookup(context.Background(), "example.com"); !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestLookupRejectsUntrustedDownloadURLsAndImagePayloads(t *testing.T) {
	for name, response := range map[string]string{
		"foreign host": `{"data":{"url":"http://127.0.0.1/admin","etag":"x"}}`,
		"userinfo":     `{"data":{"url":"https://attacker@img.logo.dev/assets/token","etag":"x"}}`,
		"nested path":  `{"data":{"url":"https://img.logo.dev/assets/token/admin","etag":"x"}}`,
		"escaped path": `{"data":{"url":"https://img.logo.dev/assets/token%2fadmin","etag":"x"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if originalHost(r) == "api.logo.dev" {
					_, _ = io.WriteString(w, response)
					return
				}
				t.Fatal("untrusted URL was requested")
			}), func(context.Context) (string, error) { return "logo-secret", nil })
			if _, err := client.Lookup(context.Background(), "example.com"); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("error = %v, want unavailable", err)
			}
		})
	}

	for name, payload := range map[string][]byte{
		"html":  []byte("<html>not an image</html>"),
		"svg":   []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		"large": []byte(strings.Repeat("x", maxImageBytes+1)),
	} {
		t.Run(name, func(t *testing.T) {
			client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if originalHost(r) == "api.logo.dev" {
					_, _ = io.WriteString(w, `{"data":{"url":"https://img.logo.dev/assets/signed-token","etag":"x"}}`)
					return
				}
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(payload)
			}), func(context.Context) (string, error) { return "logo-secret", nil })
			if _, err := client.Lookup(context.Background(), "example.com"); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("error = %v, want unavailable", err)
			}
		})
	}
}

func TestSearchReturnsValidatedCandidatesWithoutProviderURLs(t *testing.T) {
	var requests atomic.Int32
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if originalHost(r) != "api.logo.dev" || r.URL.Path != "/v2/search" || r.URL.Query().Get("limit") != "5" {
			t.Errorf("search URL = %s", r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer logo-secret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"name":"Example","domain":"example.com","logo_url":"https://img.logo.dev/leak?token=x"},{"name":"Invalid","domain":"127.0.0.1","logo_url":"ignored"}]}`)
	}), func(context.Context) (string, error) { return "logo-secret", nil })

	candidates, err := client.Search(context.Background(), " Example ")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0] != (Candidate{Name: "Example", Domain: "example.com"}) {
		t.Fatalf("candidates = %#v", candidates)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d", requests.Load())
	}
}

func TestSearchValidatesInputAndBoundsProviderResponse(t *testing.T) {
	var requests atomic.Int32
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		candidates := make([]map[string]string, maxCandidates+1)
		for i := range candidates {
			candidates[i] = map[string]string{"name": fmt.Sprintf("Brand %d", i), "domain": fmt.Sprintf("brand%d.example", i)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": candidates})
	}), func(context.Context) (string, error) { return "logo-secret", nil })
	if _, err := client.Search(context.Background(), strings.Repeat("界", maxSearchNameRunes+1)); !errors.Is(err, ErrInvalidSearch) {
		t.Fatalf("oversize search error = %v", err)
	}
	if _, err := client.Search(context.Background(), "\n\t"); !errors.Is(err, ErrInvalidSearch) {
		t.Fatalf("control search error = %v", err)
	}
	if requests.Load() != 0 {
		t.Fatal("oversize name reached provider")
	}
	for _, invalid := range []string{"", "x", "  ", "ab\ncd"} {
		if _, err := client.Search(context.Background(), invalid); !errors.Is(err, ErrInvalidSearch) {
			t.Errorf("Search(%q) error = %v", invalid, err)
		}
	}
	if _, err := client.Search(context.Background(), "example"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("oversize response error = %v", err)
	}
}

func TestNotConfiguredCredentialIsPreserved(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("provider request made without a configured credential")
	}), func(context.Context) (string, error) {
		return "", ErrNotConfigured
	})
	if _, err := client.Lookup(context.Background(), "example.com"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Lookup error = %v, want not configured", err)
	}
	if _, err := client.Search(context.Background(), "Example"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Search error = %v, want not configured", err)
	}
}

func TestCredentialIsLoadedForEveryProviderCall(t *testing.T) {
	var credential atomic.Value
	credential.Store("first-secret")
	var got atomic.Value
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[]}`)
	}), func(context.Context) (string, error) { return credential.Load().(string), nil })
	if _, err := client.Search(context.Background(), "example"); err != nil {
		t.Fatal(err)
	}
	credential.Store("second-secret")
	if _, err := client.Search(context.Background(), "example"); err != nil {
		t.Fatal(err)
	}
	if got.Load().(string) != "Bearer second-secret" {
		t.Fatalf("authorization = %q", got.Load())
	}
}
