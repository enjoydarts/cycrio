package mailprocessing

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/enjoydarts/cycrio/internal/airoutes"
	"github.com/enjoydarts/cycrio/internal/airuntime"
	"github.com/enjoydarts/cycrio/internal/modelcatalog"
)

const GmailEligibilityRequired = "gmail_ai_eligibility_required"
const GmailTermsVersion = "2026-12-01"

type GmailEligibility struct {
	ProfileID         string     `json:"profile_id"`
	PolicyVersion     int64      `json:"policy_version"`
	Version           int64      `json:"version"`
	RouteCompatible   bool       `json:"route_compatible"`
	Enabled           bool       `json:"enabled"`
	Eligible          bool       `json:"eligible"`
	OrganizationID    string     `json:"organization_id"`
	PrimaryEvidence   string     `json:"primary_evidence"`
	SecondaryEvidence string     `json:"secondary_evidence"`
	TermsVersion      string     `json:"terms_version"`
	ConfirmedAt       *time.Time `json:"confirmed_at"`
	ExpiresAt         *time.Time `json:"expires_at"`
}

type GmailEligibilityInput struct {
	ProfileID          string     `json:"profile_id"`
	PolicyVersion      int64      `json:"policy_version"`
	ExpectedVersion    int64      `json:"expected_version"`
	Enabled            bool       `json:"enabled"`
	OrganizationID     string     `json:"organization_id,omitempty"`
	PrimaryConfirmed   bool       `json:"primary_confirmed,omitempty"`
	SecondaryConfirmed bool       `json:"secondary_confirmed,omitempty"`
	PrimaryEvidence    string     `json:"primary_evidence,omitempty"`
	SecondaryEvidence  string     `json:"secondary_evidence,omitempty"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
}

type GmailEligibilityRepository interface {
	ReadGmailEligibility(context.Context, string) (GmailEligibility, error)
	SaveGmailEligibility(context.Context, string, GmailEligibilityInput) (GmailEligibility, error)
}

var gmailEvidenceID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
var gmailOrganizationID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func ValidGmailEligibility(in GmailEligibilityInput, now time.Time) bool {
	if !ValidID(in.ProfileID) || !version(in.ExpectedVersion) || !version(in.PolicyVersion) {
		return false
	}
	if !in.Enabled {
		return !in.PrimaryConfirmed && !in.SecondaryConfirmed && in.OrganizationID == "" && in.PrimaryEvidence == "" && in.SecondaryEvidence == "" && in.ExpiresAt == nil
	}
	return in.PolicyVersion > 0 && in.PrimaryConfirmed && in.SecondaryConfirmed &&
		gmailOrganizationID.MatchString(in.OrganizationID) && gmailEvidenceID.MatchString(in.PrimaryEvidence) && gmailEvidenceID.MatchString(in.SecondaryEvidence) &&
		in.ExpiresAt != nil && in.ExpiresAt.After(now)
}

func (s *Service) ReadGmailEligibility(ctx context.Context, actor string) (GmailEligibility, error) {
	if !ValidID(actor) {
		return GmailEligibility{}, ErrInvalid
	}
	repo, ok := s.repo.(GmailEligibilityRepository)
	if !ok {
		return GmailEligibility{}, ErrUnavailable
	}
	out, err := repo.ReadGmailEligibility(ctx, actor)
	return out, safe(err)
}

func (s *Service) SaveGmailEligibility(ctx context.Context, actor string, in GmailEligibilityInput) (GmailEligibility, error) {
	if !ValidID(actor) || !ValidGmailEligibility(in, time.Now()) {
		return GmailEligibility{}, ErrInvalid
	}
	repo, ok := s.repo.(GmailEligibilityRepository)
	if !ok {
		return GmailEligibility{}, ErrUnavailable
	}
	out, err := repo.SaveGmailEligibility(ctx, actor, in)
	return out, safe(err)
}

// GmailRouteCompatible requires the immutable model and a verified, pinned
// OpenRouter route. Account-specific eligibility is checked separately.
func GmailRouteCompatible(p airuntime.Profile) bool {
	route := p.RouteProof
	return p.Primary.Provider == modelcatalog.TypeSafeProvider && p.Primary.ModelID == modelcatalog.TypeSafeModelID &&
		p.Secondary.Provider == "openrouter" && route != nil && route.ZDR && !route.Ambiguous &&
		route.SourceURL == airoutes.SourceURL && p.OpenRouterProvider != "" &&
		route.Tag == p.OpenRouterProvider && route.UpstreamModelID == p.Secondary.ModelID
}

func GoogleIMAPHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "imap.gmail.com", "imap.googlemail.com":
		return true
	}
	return false
}

func workSourcePermitted(w Work) bool {
	switch w.Credential.Provider {
	case "gmail":
		return w.GmailAIAllowed && GmailRouteCompatible(w.Profile)
	case "imap":
		return !GoogleIMAPHost(w.Credential.Host)
	case "outlook", "fastmail", "franklymail":
		return true
	}
	return false
}
