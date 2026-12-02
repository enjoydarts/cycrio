//go:build integration

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/enjoydarts/cycrio/internal/apitokens"
	"github.com/enjoydarts/cycrio/internal/auth"
	"github.com/enjoydarts/cycrio/internal/database"
	"github.com/enjoydarts/cycrio/internal/subscriptions"
	"github.com/google/uuid"
)

func TestExternalAPIPaymentsOwnerWindowAndRevocation(t *testing.T) {
	ctx := context.Background()
	pool := processingHTTPPool(t, ctx)
	c := configured()
	store := database.NewStore(pool)
	owner, err := store.AllowIdentity(ctx, c.Issuer(), "test_owner", false)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.AllowIdentity(ctx, c.Issuer(), "test_other", false)
	if err != nil {
		t.Fatal(err)
	}
	contracts := database.NewSubscriptionRepository(pool)
	add := func(owner, service, date string) string {
		t.Helper()
		row, err := contracts.Create(ctx, owner, subscriptions.CreateInput{
			Values:    subscriptions.Values{Service: service, Status: "active", ContractKind: "recurring", NextBillingMode: "manual", NextBillingDate: &date},
			RequestID: uuid.NewString(), Confirmed: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	owned := add(owner.ID, "Netflix", "2026-12-02")
	add(owner.ID, "Outside requested window", "2026-12-09")
	add(other.ID, "Foreign", "2026-12-03")
	verify := verifyFunc(func(_ context.Context, token string) (auth.Identity, error) {
		return auth.Identity{Issuer: c.Issuer(), Subject: token}, nil
	})
	clock := func() time.Time { return time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC) }
	h := NewHandler(c, verify, store.FindPrincipal, pool.Ping, WithExternalAPI(database.NewAPITokenRepository(pool), database.NewReportsRepository(pool, clock)))
	issue := credentialRequest(h, http.MethodPost, "/v1/api-tokens", `{"name":"integration test"}`, "Bearer test_owner", "http://localhost:3100", "application/json")
	var issued apitokens.Issued
	if issue.Code != 201 || json.Unmarshal(issue.Body.Bytes(), &issued) != nil || issued.Secret == "" {
		t.Fatal("token issuance failed", issue.Code)
	}
	read := func() *httptest.ResponseRecorder {
		return request(h, http.MethodGet, upcomingPath+"?days=7", "Bearer "+issued.Secret, "")
	}
	resp := read()
	var payload struct {
		Upcoming []upcomingPayment `json:"upcoming"`
	}
	if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &payload) != nil || len(payload.Upcoming) != 1 || payload.Upcoming[0].SubscriptionID != owned || payload.Upcoming[0].Date != "2026-12-02" || payload.Upcoming[0].LogoURL == nil {
		t.Fatal("wrong response population", resp.Code, resp.Body.String())
	}
	path := "/v1/api-tokens/" + issued.Token.ID
	if w := request(h, http.MethodDelete, path, "Bearer test_other", "http://localhost:3100"); w.Code != 204 || read().Code != 200 {
		t.Fatal("another user revoked the token", w.Code)
	}
	if w := request(h, http.MethodDelete, path, "Bearer test_owner", "http://localhost:3100"); w.Code != 204 || read().Code != 401 {
		t.Fatal("revoked token could still read payments", w.Code)
	}
}
