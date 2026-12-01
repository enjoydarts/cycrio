package mailoauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/enjoydarts/cycrio/internal/maildiagnostics"
)

const (
	GmailMCPCredentialProvider = "gmail_mcp_oauth"
	gmailReadOnlyScope         = "https://www.googleapis.com/auth/gmail.readonly"
	googleUserInfoURL          = "https://openidconnect.googleapis.com/v1/userinfo"
)

var gmailMCPProjectPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
var gmailSubjectPattern = regexp.MustCompile(`^[\x21-\x7e]{1,255}$`)

func ValidGmailMCPProject(project string) bool {
	return gmailMCPProjectPattern.MatchString(project)
}

func ValidGmailSubject(subject string) bool {
	return gmailSubjectPattern.MatchString(subject)
}

func sufficientGmailScope(scope string) bool {
	var gmail, openID, email bool
	for _, item := range strings.Fields(scope) {
		switch item {
		case gmailReadOnlyScope:
			gmail = true
		case "openid":
			openID = true
		case "email", "https://www.googleapis.com/auth/userinfo.email":
			email = true
		default:
			return false
		}
	}
	return gmail && openID && email
}

func googleInvalidGrant(body []byte) bool {
	var payload struct {
		Error string `json:"error"`
	}
	return json.Unmarshal(body, &payload) == nil && payload.Error == "invalid_grant"
}

// Fetch the subject bound to the access token at Google's fixed OpenID endpoint.
// The verified email confirms identity and is discarded after the check.
func (c *Client) gmailSubject(ctx context.Context, access string) (string, error) {
	fail := func(status int) (string, error) {
		return "", maildiagnostics.Failure("gmail_identity_unverified", "gmail", "oauth_identity", status, nil, nil, nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, googleUserInfoURL, nil)
	if err != nil {
		return fail(0)
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return fail(0)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fail(res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, (64<<10)+1))
	defer clear(body)
	if err != nil || len(body) > 64<<10 || !utf8.Valid(body) {
		return fail(res.StatusCode)
	}
	var identity struct {
		Subject       string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
	}
	if json.Unmarshal(body, &identity) != nil || !identity.EmailVerified || !ValidGmailSubject(identity.Subject) || len(identity.Email) > 320 {
		return fail(res.StatusCode)
	}
	address, err := mail.ParseAddress(identity.Email)
	if err != nil || address.Name != "" || address.Address != identity.Email {
		return fail(res.StatusCode)
	}
	return identity.Subject, nil
}
