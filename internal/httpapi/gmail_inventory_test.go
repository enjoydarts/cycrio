package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/enjoydarts/cycrio/internal/mailprocessing"
)

type gmailInventoryFixture struct{ processingFixture }

func (f *gmailInventoryFixture) GmailRetentionInventory(ctx context.Context, owner, account string) (mailprocessing.GmailRetentionInventory, error) {
	f.record(ctx, owner, account)
	return mailprocessing.GmailRetentionInventory{Records: map[string]int64{"discovered_messages": 2}, MixedSourceContracts: 1, Unresolved: []string{"contract_field_provenance"}}, f.err
}

func TestGmailRetentionInventoryHTTPUsesAuthenticatedOwner(t *testing.T) {
	f := &gmailInventoryFixture{}
	path := "/v1/mail/accounts/33a36127-e5c3-4d01-b9fb-71cfd468ffb6/gmail-retention-inventory"
	h := processingHandler(f, "user")
	for _, tc := range []struct {
		path, token string
		status      int
	}{
		{path, "", http.StatusUnauthorized},
		{path + "?owner_id=another-user", "Bearer valid", http.StatusBadRequest},
	} {
		out := credentialRequest(h, "GET", tc.path, "", tc.token, "http://localhost:3100", "")
		if out.Code != tc.status || f.calls != 0 {
			t.Fatalf("inventory request returned %d, expected %d", out.Code, tc.status)
		}
	}
	out := credentialRequest(h, "GET", path, "", "Bearer valid", "http://localhost:3100", "")
	var body map[string]json.RawMessage
	if out.Code != http.StatusOK || out.Header().Get("Cache-Control") != "no-store" || f.calls != 1 || f.actor != "authenticated-owner" || f.account != "33a36127-e5c3-4d01-b9fb-71cfd468ffb6" || json.Unmarshal(out.Body.Bytes(), &body) != nil || len(body) != 3 || string(body["mixed_source_contracts"]) != "1" || len(body["records"]) == 0 || len(body["unresolved"]) == 0 {
		t.Fatal("unexpected inventory response", out.Code)
	}
	f.err = mailprocessing.ErrNotFound
	out = credentialRequest(h, "GET", path, "", "Bearer valid", "http://localhost:3100", "")
	if out.Code != http.StatusNotFound {
		t.Fatal("missing inventory did not return 404", out.Code)
	}
}
