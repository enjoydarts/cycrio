package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/apitokens"
	"github.com/enjoydarts/cycrio/internal/auth"
	"github.com/enjoydarts/cycrio/internal/database"
	"github.com/enjoydarts/cycrio/internal/reports"
)

const upcomingPath = "/v1/external/subscriptions/upcoming"
const fakeAPISecret = "cycrio_pat_synthetic_token_for_tests"

type apiTokenFixture struct {
	owner string
	name  string
	issue int
	read  int
}

func (f *apiTokenFixture) List(_ context.Context, owner string) ([]apitokens.Token, error) {
	f.owner = owner
	return nil, nil
}

func (f *apiTokenFixture) Issue(_ context.Context, owner, name string) (apitokens.Issued, error) {
	f.owner, f.name = owner, name
	f.issue++
	return apitokens.Issued{Token: apitokens.Token{ID: subscriptionUUID, Name: name, CreatedAt: time.Now()}, Secret: fakeAPISecret}, nil
}

func (f *apiTokenFixture) Revoke(_ context.Context, owner, _ string) error {
	f.owner = owner
	return nil
}

func (f *apiTokenFixture) Authenticate(_ context.Context, secret string) (string, error) {
	f.read++
	if secret != fakeAPISecret {
		return "", apitokens.ErrUnauthorized
	}
	return subscriptionUUID, nil
}

type upcomingFixture struct {
	calls int
	owner string
	days  int
}

func (f *upcomingFixture) Upcoming(_ context.Context, owner string, days int) (reports.UpcomingPayments, error) {
	f.calls++
	f.owner, f.days = owner, days
	return reports.UpcomingPayments{From: "2026-12-02", Until: "2027-01-01", Timezone: "Asia/Tokyo", Upcoming: []reports.Due{{Service: "Netflix Premium", Date: "2026-12-12"}, {Service: "private custom brand", Date: "2026-12-23"}}}, nil
}

func externalAPIHandler(tokens *apiTokenFixture, upcoming *upcomingFixture) http.Handler {
	c := configured()
	c.AllowedOrigins = []string{"https://ui.example.test", "http://localhost:3100"}
	verify := verifyFunc(func(_ context.Context, token string) (auth.Identity, error) {
		if token != "clerk-session" {
			return auth.Identity{}, auth.ErrInvalidToken
		}
		return auth.Identity{}, nil
	})
	lookup := func(context.Context, string, string) (database.Principal, error) {
		return database.Principal{ID: subscriptionUUID, Role: "user"}, nil
	}
	return NewHandler(c, verify, lookup, nil, WithExternalAPI(tokens, upcoming))
}

func TestUpcomingExternalUsesTokenOwnerAndFirstPartyLogos(t *testing.T) {
	tokens, upcoming := &apiTokenFixture{}, &upcomingFixture{}
	w := request(externalAPIHandler(tokens, upcoming), "GET", upcomingPath, "Bearer "+fakeAPISecret, "")
	if w.Code != 200 || upcoming.owner != subscriptionUUID || upcoming.days != 30 || tokens.read != 1 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("response %d %s, upcoming %+v", w.Code, w.Body.String(), upcoming)
	}
	var response struct {
		Upcoming []struct {
			LogoURL *string `json:"logo_url"`
		} `json:"upcoming"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Upcoming) != 2 || response.Upcoming[0].LogoURL == nil || *response.Upcoming[0].LogoURL != "https://ui.example.test/service-logos/netflix.svg" || response.Upcoming[1].LogoURL != nil {
		t.Fatalf("wrong logos: %s, %v", w.Body.String(), err)
	}
}

func TestExternalTokenCannotUseSessionRoutesAndQueriesAreStrict(t *testing.T) {
	tokens, upcoming := &apiTokenFixture{}, &upcomingFixture{}
	h := externalAPIHandler(tokens, upcoming)
	for _, token := range []string{"", "Bearer clerk-session", "Basic " + fakeAPISecret, "Bearer " + fakeAPISecret + " extra"} {
		if w := request(h, "GET", upcomingPath, token, ""); w.Code != 401 {
			t.Fatalf("invalid authentication accepted: %d %s", w.Code, w.Body.String())
		}
	}
	for _, suffix := range []string{"?", "?days=0", "?days=366", "?days=two", "?days=10&days=11", "?owner_id=" + subscriptionUUID, "?days=%zz"} {
		if w := request(h, "GET", upcomingPath+suffix, "Bearer "+fakeAPISecret, ""); w.Code != 400 {
			t.Fatalf("invalid query accepted %s: %d", suffix, w.Code)
		}
	}
	if upcoming.calls != 0 {
		t.Fatal("read payments after invalid request")
	}
	if w := request(h, "GET", "/v1/subscriptions", "Bearer "+fakeAPISecret, ""); w.Code != 401 {
		t.Fatal("read-only token authenticated to a session route", w.Code)
	}
	if w := request(h, "GET", upcomingPath+"?days=365", "bearer "+fakeAPISecret, ""); w.Code != 200 || upcoming.days != 365 {
		t.Fatal("valid date window not accepted", w.Code, upcoming.days)
	}
}

func TestAPITokenManagementUsesSessionAndReturnsSecretOnlyAtIssue(t *testing.T) {
	tokens := &apiTokenFixture{}
	h := externalAPIHandler(tokens, &upcomingFixture{})
	for _, test := range []struct {
		auth, body string
		status     int
	}{{"Bearer " + fakeAPISecret, `{"name":"Automation"}`, 401}, {"Bearer clerk-session", `{"name":"A","owner_id":"foreign"}`, 400}, {"Bearer clerk-session", `{"name":"A","name":"B"}`, 400}, {"Bearer clerk-session", `{"name":"Automation"}`, 201}} {
		r := httptest.NewRequest("POST", "/v1/api-tokens", strings.NewReader(test.body))
		r.Header.Set("Origin", "https://ui.example.test")
		r.Header.Set("Authorization", test.auth)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != test.status || strings.Contains(w.Body.String(), fakeAPISecret) != (test.status == 201) {
			t.Fatalf("issue response %d %s", w.Code, w.Body.String())
		}
	}
	if tokens.issue != 1 || tokens.owner != subscriptionUUID || tokens.name != "Automation" {
		t.Fatal("invalid requests reached issuance", tokens)
	}
	list := request(h, "GET", "/v1/api-tokens", "Bearer clerk-session", "https://ui.example.test")
	if list.Code != 200 || !strings.Contains(list.Body.String(), `"tokens":[]`) || strings.Contains(list.Body.String(), fakeAPISecret) {
		t.Fatal("invalid token list", list.Code, list.Body.String())
	}
	if w := request(h, "DELETE", "/v1/api-tokens/"+subscriptionUUID, "Bearer clerk-session", "https://ui.example.test"); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal("invalid revoke response", w.Code, w.Body.String())
	}
}
