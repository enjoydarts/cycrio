// Package mailoauth implements provider OAuth consent and token exchange.
package mailoauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/enjoydarts/cycrio/internal/maildiagnostics"
)

type Config struct {
	ClientID, ClientSecret, RedirectURI string
	ProjectID                           string `json:",omitempty"`
	// Standard is an administrator's confirmation of the project's usage tier.
	Standard   bool `json:",omitempty"`
	DailyLimit int  `json:",omitempty"`
}
type Token struct {
	AccessToken, RefreshToken string
	Expiry                    time.Time
	GmailSubject              string `json:"-"`
}
type Client struct{ http *http.Client }

// NewClient copies the supplied client and always rejects token-endpoint redirects.
func NewClient(source *http.Client) *Client {
	h := http.Client{Timeout: 20 * time.Second}
	if source != nil {
		h = *source
		if h.Timeout <= 0 {
			h.Timeout = 20 * time.Second
		}
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{http: &h}
}

func ValidateConfig(provider string, c Config) bool {
	if provider != "gmail" && provider != "outlook" {
		return false
	}
	if strings.TrimSpace(c.ClientID) == "" || len(c.ClientID) > 4096 || strings.TrimSpace(c.ClientSecret) == "" || len(c.ClientSecret) > 16384 {
		return false
	}
	if provider == "gmail" {
		if !c.Standard || !ValidGmailMCPProject(c.ProjectID) || c.DailyLimit < 0 || c.DailyLimit > 5000 {
			return false
		}
	} else if c.Standard || c.ProjectID != "" || c.DailyLimit != 0 {
		return false
	}
	u, err := url.Parse(c.RedirectURI)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.Contains(c.RedirectURI, "#") || u.Opaque != "" || u.Path != "/v1/mail/oauth/callback/"+provider || u.RawPath != "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
}

func providerEndpoints(provider string) (authorize, token, scope string) {
	if provider == "gmail" {
		return "https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token", "openid email " + gmailReadOnlyScope
	}
	return "https://login.microsoftonline.com/consumers/oauth2/v2.0/authorize", "https://login.microsoftonline.com/consumers/oauth2/v2.0/token", "https://graph.microsoft.com/Mail.Read offline_access"
}

func (*Client) AuthorizeURL(provider string, c Config, state, challenge string) (string, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(challenge)
	if !ValidateConfig(provider, c) || state == "" || len(state) > 1024 || err != nil || len(decoded) != 32 {
		return "", mailaccounts.ErrInvalid
	}
	endpoint, _, scope := providerEndpoints(provider)
	q := url.Values{"client_id": {c.ClientID}, "redirect_uri": {c.RedirectURI}, "response_type": {"code"}, "scope": {scope}, "state": {state}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	if provider == "gmail" {
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
	} else {
		q.Set("response_mode", "query")
	}
	return endpoint + "?" + q.Encode(), nil
}

func validVerifier(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~", r)) {
			return false
		}
	}
	return true
}

func (c *Client) Exchange(ctx context.Context, provider string, config Config, code, verifier string) (Token, error) {
	if !ValidateConfig(provider, config) || code == "" || len(code) > 16384 || !validVerifier(verifier) {
		return Token{}, mailaccounts.ErrInvalid
	}
	token, err := c.requestToken(ctx, provider, config, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {config.RedirectURI}}, "")
	if err != nil || provider != "gmail" {
		return token, err
	}
	subject, err := c.gmailSubject(ctx, token.AccessToken)
	if err != nil {
		return Token{}, err
	}
	token.GmailSubject = subject
	return token, nil
}

func (c *Client) Refresh(ctx context.Context, provider string, config Config, refresh string) (Token, error) {
	if !ValidateConfig(provider, config) || !validTokenValue(refresh) {
		return Token{}, mailaccounts.ErrInvalid
	}
	return c.requestToken(ctx, provider, config, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}, refresh)
}

func validTokenValue(token string) bool {
	if token == "" || len(token) > 32768 {
		return false
	}
	for _, r := range token {
		if r <= 32 || r == 127 {
			return false
		}
	}
	return true
}

func sufficientScope(provider, scope string) bool {
	if provider == "gmail" {
		return sufficientGmailScope(scope)
	}
	for _, s := range strings.Fields(scope) {
		if provider == "outlook" && (strings.EqualFold(s, "Mail.Read") || strings.EqualFold(s, "https://graph.microsoft.com/Mail.Read")) {
			return true
		}
	}
	return false
}

func (c *Client) requestToken(ctx context.Context, provider string, config Config, form url.Values, previousRefresh string) (Token, error) {
	_, endpoint, scope := providerEndpoints(provider)
	form.Set("client_id", config.ClientID)
	form.Set("client_secret", config.ClientSecret)
	if provider == "outlook" {
		form.Set("scope", scope)
	}
	secrets := []string{config.ClientID, config.ClientSecret, previousRefresh}
	for _, field := range []string{"code", "code_verifier", "refresh_token"} {
		secrets = append(secrets, form[field]...)
	}
	fail := func(code string, status int, headers http.Header, body []byte, cause error) (Token, error) {
		if provider == "gmail" {
			return Token{}, maildiagnostics.Failure(code, provider, "oauth_token", status, nil, nil, nil)
		}
		return Token{}, maildiagnostics.Failure(code, provider, "oauth_token", status, headers, body, cause, secrets...)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return fail("connection_failed", 0, nil, nil, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return fail("connection_failed", 0, nil, nil, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		code := "connection_failed"
		if res.StatusCode == 400 || res.StatusCode == 401 || res.StatusCode == 403 {
			code = "authentication_failed"
		}
		body, readErr := io.ReadAll(io.LimitReader(res.Body, 65537))
		if len(body) > 65536 {
			body = nil
		}
		if provider == "gmail" && res.StatusCode == http.StatusBadRequest && previousRefresh != "" && readErr == nil && googleInvalidGrant(body) {
			code = "reauthorization_required"
		}
		return fail(code, res.StatusCode, res.Header, body, readErr)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(body) > 65536 {
		return fail("invalid_response", res.StatusCode, res.Header, nil, err)
	}
	var payload struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		TokenType    string  `json:"token_type"`
		ExpiresIn    int64   `json:"expires_in"`
		Scope        *string `json:"scope"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fail("invalid_response", res.StatusCode, res.Header, nil, err)
	}
	if !validTokenValue(payload.AccessToken) || !strings.EqualFold(payload.TokenType, "Bearer") || payload.ExpiresIn <= 0 || payload.ExpiresIn > int64((1<<63-1)/int64(time.Second)) {
		return fail("invalid_response", res.StatusCode, res.Header, nil, nil)
	}
	// Refresh responses may omit scope when it is unchanged (RFC 6749 section 6).
	if payload.Scope == nil && previousRefresh == "" || payload.Scope != nil && !sufficientScope(provider, *payload.Scope) {
		return fail("invalid_response", res.StatusCode, res.Header, nil, nil)
	}
	if payload.RefreshToken == "" {
		payload.RefreshToken = previousRefresh
	}
	if !validTokenValue(payload.RefreshToken) {
		return fail("invalid_response", res.StatusCode, res.Header, nil, nil)
	}
	return Token{AccessToken: payload.AccessToken, RefreshToken: payload.RefreshToken, Expiry: time.Now().UTC().Add(time.Duration(payload.ExpiresIn) * time.Second)}, nil
}
