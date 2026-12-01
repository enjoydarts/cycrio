package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/enjoydarts/cycrio/internal/mailprocessing"
)

type gmailEligibilityFixture struct {
	processingFixture
	input mailprocessing.GmailEligibilityInput
}

func (f *gmailEligibilityFixture) ReadGmailEligibility(ctx context.Context, actor string) (mailprocessing.GmailEligibility, error) {
	f.record(ctx, actor, "")
	return mailprocessing.GmailEligibility{}, nil
}

func (f *gmailEligibilityFixture) SaveGmailEligibility(ctx context.Context, actor string, in mailprocessing.GmailEligibilityInput) (mailprocessing.GmailEligibility, error) {
	f.record(ctx, actor, "")
	f.input = in
	return mailprocessing.GmailEligibility{ProfileID: in.ProfileID}, nil
}

func TestGmailEligibilityHTTPRestrictsAccessAndValidatesWireFields(t *testing.T) {
	fixture := &gmailEligibilityFixture{}
	const path = "/v1/admin/mail-processing/gmail-eligibility"
	const input = `{"profile_id":"12345678-1234-4234-8234-123456789abc","policy_version":7,"expected_version":0,"enabled":true,"organization_id":"synthetic-org","primary_confirmed":true,"secondary_confirmed":true,"primary_evidence":"review-1","secondary_evidence":"review-2","expires_at":"2099-01-01T00:00:00Z"}`
	request := func(h http.Handler, method, body string) int {
		return credentialRequest(h, method, path, body, "Bearer valid", "http://localhost:3100", "application/json").Code
	}
	user := processingHandler(fixture, "user")
	if request(user, "GET", "") != http.StatusForbidden || request(user, "PUT", input) != http.StatusForbidden || fixture.calls != 0 {
		t.Fatal("non-admin accessed eligibility")
	}
	admin := processingHandler(fixture, "platform_admin")
	if request(admin, "PUT", strings.TrimSuffix(input, "}")+`,"api_key":"synthetic"}`) != http.StatusBadRequest || fixture.calls != 0 {
		t.Fatal("unexpected private field was accepted")
	}
	if request(admin, "PUT", input) != http.StatusOK || fixture.calls != 1 || !fixture.input.SecondaryConfirmed || fixture.input.ExpiresAt == nil || fixture.input.ExpiresAt.Year() != 2099 || fixture.actor != "authenticated-owner" {
		t.Fatal("admin request did not reach the typed handler")
	}
}
