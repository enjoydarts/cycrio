package modelcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestTypeSafeModelsUseDirectAPI(t *testing.T) {
	f := NewFetcher(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.String() != "https://api.typesafe.ai/v1/models" || r.Header.Get("Authorization") != "Bearer dummy-typesafe-key" || r.Body != nil {
			t.Fatal("unexpected TypeSafe catalog request")
		}
		body := `{"models":[{"name":"jev-1.14.0","description":"System One","release_date":"2026-10-14"},{"name":"jev-latest","description":"Latest model alias","release_date":"2026-10-14"}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	}), func(_ context.Context, provider string) ([]byte, error) {
		if provider != "typesafe" {
			t.Fatal("TypeSafe catalog used a different provider credential")
		}
		return []byte("dummy-typesafe-key"), nil
	})
	entries, err := f.Fetch(context.Background(), "typesafe", "")
	if err != nil || len(entries) != 2 {
		t.Fatalf("fetch TypeSafe catalog: %d entries, %v", len(entries), err)
	}
	fixed := entries[0].Model
	var metadata map[string]string
	if err := json.Unmarshal(fixed.RawMetadata, &metadata); err != nil || metadata["description"] != "System One" || metadata["release_date"] != "2026-10-14" {
		t.Fatal("model description and release date were lost", err)
	}
	if fixed.Provider != "typesafe" || fixed.ModelID != "jev-1.14.0" || fixed.TextInput == nil || !*fixed.TextInput || fixed.StructuredOutput == nil || *fixed.StructuredOutput || entries[0].Price != nil || entries[1].Model.ModelID != "jev-latest" {
		t.Fatal("unexpected normalized TypeSafe model")
	}
}

func TestTypeSafeModelsRejectMalformedMetadata(t *testing.T) {
	for _, body := range []string{
		`{"models":null}`,
		`{"models":[{"description":"missing name","release_date":"2026-10-14"}]}`,
		`{"models":[{"name":"jev-latest","release_date":"2026-10-14"}]}`,
		`{"models":[{"name":"jev-latest","description":"missing release date"}]}`,
		`{"models":[{"name":"jev-latest","description":"invalid date","release_date":"2026-02-29"}]}`,
		`{"models":[{"name":"jev-latest","description":"alias","release_date":"2026-10-14"},{"name":"jev-latest","description":"duplicate","release_date":"2026-10-14"}]}`,
	} {
		f := NewFetcher(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		}), func(context.Context, string) ([]byte, error) { return []byte("dummy-typesafe-key"), nil })
		if _, err := f.Fetch(context.Background(), "typesafe", ""); !errors.Is(err, ErrUnavailable) {
			t.Fatal("invalid metadata was not reported as an unavailable catalog", err)
		}
	}
}

func TestTypeSafeModelsRequireDedicatedCredential(t *testing.T) {
	f := NewFetcher(roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("TypeSafe catalog should not run without its credential")
		return nil, nil
	}), nil)
	if _, err := f.Fetch(context.Background(), "typesafe", ""); !errors.Is(err, ErrCredentialsRequired) {
		t.Fatal("missing credential was not reported", err)
	}
}

func TestTypeSafePrimaryOnlyAcceptsFixedModel(t *testing.T) {
	for _, item := range []struct {
		provider string
		model    string
		want     bool
	}{
		{"typesafe", "jev-1.14.0", true},
		{"typesafe", "jev-latest", false},
		{"typesafe", "jev-1.14.0-preview", false},
		{"typesafe", "jev-1.13.0", false},
		{"typesafe", "d1.1", false},
		{"openrouter", "jev-1.14.0", false},
		{"liquid", "d1", true},
		{"liquid", "d1.1", true},
		{"liquid", "d1-custom", true},
		{"liquid", "d1/custom", true},
	} {
		if ValidPrimaryModel(item.provider, item.model) != item.want {
			t.Errorf("unexpected primary model eligibility for %q/%q", item.provider, item.model)
		}
	}
}
