package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/enjoydarts/cycrio/internal/auth"
	"github.com/enjoydarts/cycrio/internal/database"
	"github.com/enjoydarts/cycrio/internal/externallogos"
)

func TestServiceLogoEndpointsRequireAuthentication(t *testing.T) {
	handler := NewHandler(configured(), nil, nil, nil)
	for _, route := range []struct{ method, path string }{
		{"GET", "/v1/subscriptions/" + subscriptionUUID + "/logo"},
		{"POST", "/v1/service-logos/search"},
	} {
		w := credentialRequest(handler, route.method, route.path, "", "", "http://localhost:3100", "application/json")
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: got %d, want 401", route.method, route.path, w.Code)
		}
	}
}

type serviceLogosFixture struct {
	owner, id, name string
	err             error
	automaticSearch bool
	searchAutomatic bool
}

func (f *serviceLogosFixture) Logo(_ context.Context, owner, id string) (externallogos.Logo, error) {
	f.owner, f.id = owner, id
	return externallogos.Logo{Bytes: []byte("image"), ContentType: "image/webp"}, f.err
}

func (f *serviceLogosFixture) Search(_ context.Context, owner, name string, automatic bool) ([]externallogos.Candidate, error) {
	f.owner, f.name, f.searchAutomatic = owner, name, automatic
	if automatic && !f.automaticSearch {
		return []externallogos.Candidate{}, nil
	}
	return []externallogos.Candidate{{Name: "Example", Domain: "example.com"}}, f.err
}

func (f *serviceLogosFixture) LogoSearchPreference(context.Context, string) (bool, error) {
	return f.automaticSearch, f.err
}

func (f *serviceLogosFixture) SaveLogoSearchPreference(_ context.Context, _ string, enabled bool) error {
	f.automaticSearch = enabled
	return f.err
}

func TestServiceLogoImageAndExplicitSearch(t *testing.T) {
	fixture := &serviceLogosFixture{}
	handler := NewHandler(configured(), verifyFunc(func(context.Context, string) (auth.Identity, error) { return auth.Identity{}, nil }), func(context.Context, string, string) (database.Principal, error) {
		return database.Principal{ID: subscriptionUUID, Role: "user"}, nil
	}, nil, WithServiceLogos(fixture))
	const id = "9e3fc42c-30d2-4ca1-9918-4f100f91a9e3"
	path := "/v1/subscriptions/" + id + "/logo"
	request := func(method, path, body string) (int, http.Header, string) {
		w := credentialRequest(handler, method, path, body, "Bearer valid", "http://localhost:3100", "application/json")
		return w.Code, w.Header(), w.Body.String()
	}
	code, headers, content := request("GET", path, "")
	if code != 200 || headers.Get("Content-Type") != "image/webp" || headers.Get("Cache-Control") != "no-store" || content != "image" || fixture.owner != subscriptionUUID || fixture.id != id {
		t.Fatal(code, headers, content, fixture)
	}
	fixture.err = externallogos.ErrNotFound
	if status, _, _ := request("GET", path, ""); status != 404 {
		t.Fatal("logo missing", status)
	}
	fixture.err = nil
	const search = "/v1/service-logos/search"
	if status, _, content := request("GET", "/v1/service-logos/preferences", ""); status != 200 || content != "{\"automatic_search\":false}\n" {
		t.Fatal("preference did not default off", status, content)
	}
	if status, _, _ := request("POST", search, `{"name":"Valid","name":"Duplicate"}`); status != 400 || fixture.name != "" {
		t.Fatal("invalid search reached provider", status, fixture.name)
	}
	code, _, content = request("POST", search, `{"name":" Example "}`)
	var body struct {
		Candidates []map[string]string `json:"candidates"`
	}
	if code != 200 || json.Unmarshal([]byte(content), &body) != nil || len(body.Candidates) != 1 || len(body.Candidates[0]) != 2 || body.Candidates[0]["domain"] != "example.com" || fixture.name != "Example" {
		t.Fatal(code, content, fixture)
	}
	if status, _, content := request("POST", search, `{"name":"Example","automatic":true}`); status != 200 || json.Unmarshal([]byte(content), &body) != nil || len(body.Candidates) != 0 || fixture.name != "Example" {
		t.Fatal("automatic lookup ignored default-off preference", status, content, fixture)
	}
	if status, _, _ := request("PUT", "/v1/service-logos/preferences", `{"automatic_search":true}`); status != 200 || !fixture.automaticSearch {
		t.Fatal("preference was not saved", status, fixture)
	}
	if status, _, content := request("POST", search, `{"name":"Example","automatic":true}`); status != 200 || json.Unmarshal([]byte(content), &body) != nil || len(body.Candidates) != 1 {
		t.Fatal("enabled automatic lookup did not search", status, content)
	}
}
