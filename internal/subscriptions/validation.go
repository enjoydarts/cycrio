package subscriptions

import (
	"net"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/net/idna"
)

var decimal = regexp.MustCompile(`^[0-9]{1,24}(\.[0-9]{1,12})?$`)
var currency = regexp.MustCompile(`^[A-Z]{3}$`)
var domainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// NormalizeLogoDomain accepts a public DNS hostname and returns its canonical
// ASCII form for the logo provider. Callers never provide a URL to fetch.
func NormalizeLogoDomain(value *string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	domain := strings.TrimSpace(*value)
	domain = strings.TrimSuffix(domain, ".")
	if domain == "" {
		return nil, ErrInvalid
	}
	domain, err := idna.Lookup.ToASCII(domain)
	if err != nil {
		return nil, ErrInvalid
	}
	domain = strings.ToLower(domain)
	if len(domain) > 253 || net.ParseIP(domain) != nil {
		return nil, ErrInvalid
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return nil, ErrInvalid
	}
	for _, label := range labels {
		if len(label) > 63 || !domainLabel.MatchString(label) {
			return nil, ErrInvalid
		}
	}
	last := labels[len(labels)-1]
	if !strings.ContainsAny(last, "abcdefghijklmnopqrstuvwxyz") || slices.Contains([]string{"example", "invalid", "localhost", "local", "test", "internal", "home", "lan", "onion"}, last) {
		return nil, ErrInvalid
	}
	return &domain, nil
}

func ValidID(id string) bool { return uuid.Validate(id) == nil && len(id) == 36 }
func validLabel(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) >= 1 && utf8.RuneCountInString(s) <= 200
}
func Normalize(v Values) (Values, error) {
	logoDomain, logoDomainErr := NormalizeLogoDomain(v.LogoDomain)
	if logoDomainErr != nil {
		return Values{}, logoDomainErr
	}
	v.LogoDomain = logoDomain
	if !slices.Contains([]string{"", "automatic", "manual"}, v.NextBillingMode) {
		return Values{}, ErrInvalid
	}
	if v.ContractKind == "" {
		v.ContractKind = "unknown"
	}
	if !slices.Contains([]string{"unknown", "recurring", "fixed_term"}, v.ContractKind) {
		return Values{}, ErrInvalid
	}
	if v.ContractKind == "fixed_term" && (v.Amount != nil || v.Currency != nil || v.IntervalUnit != nil || v.IntervalCount != nil || v.NextBillingDate != nil) {
		return Values{}, ErrInvalid
	}
	v.Service = strings.TrimSpace(v.Service)
	if !validLabel(v.Service) || !slices.Contains([]string{"active", "ended", "unknown"}, v.Status) {
		return Values{}, ErrInvalid
	}
	if v.Plan != nil {
		p := strings.TrimSpace(*v.Plan)
		if !validLabel(p) {
			return Values{}, ErrInvalid
		}
		v.Plan = &p
	}
	if (v.Amount == nil) != (v.Currency == nil) || v.Amount != nil && (!decimal.MatchString(*v.Amount) || !currency.MatchString(*v.Currency)) {
		return Values{}, ErrInvalid
	}
	if (v.IntervalUnit == nil) != (v.IntervalCount == nil) || v.IntervalUnit != nil && (!slices.Contains([]string{"day", "week", "month", "year"}, *v.IntervalUnit) || *v.IntervalCount < 1 || *v.IntervalCount > 10000) {
		return Values{}, ErrInvalid
	}
	for _, date := range []*string{v.NextBillingDate, v.EffectiveDate, v.AccessEndDate, v.TrialEndDate} {
		if date == nil {
			continue
		}
		d, e := time.Parse("2006-01-02", *date)
		if e != nil || d.Format("2006-01-02") != *date || d.Year() < 1 {
			return Values{}, ErrInvalid
		}
	}
	return v, nil
}
func ValidSource(id *string, index *int) bool {
	return id == nil && index == nil || id != nil && index != nil && ValidID(*id) && *index >= 0 && *index < 32
}
func NormalizeCreate(in CreateInput) (CreateInput, error) {
	if !in.Confirmed || !ValidID(in.RequestID) || !ValidAdditionalSources(in.SourceResultID, in.SourceEventIndex, in.AdditionalSources) {
		return CreateInput{}, ErrInvalid
	}
	if in.NextBillingMode == "" {
		in.NextBillingMode = "manual"
		if in.SourceResultID != nil && in.NextBillingDate == nil {
			in.NextBillingMode = "automatic"
		}
	}
	if in.NextBillingMode == "automatic" {
		in.NextBillingDate = nil
	}
	v, e := Normalize(in.Values)
	in.Values = v
	return in, e
}
func NormalizeUpdate(in UpdateInput) (UpdateInput, error) {
	if !in.Confirmed || in.ExpectedVersion < 1 {
		return UpdateInput{}, ErrInvalid
	}
	v, e := Normalize(in.Values)
	in.Values = v
	return in, e
}
func ValidSourceInput(in SourceInput) bool {
	return in.Confirmed && in.ExpectedVersion > 0 && ValidAdditionalSources(&in.SourceResultID, &in.SourceEventIndex, in.AdditionalSources)
}
func NormalizeName(in NameInput) (NameInput, error) {
	if !in.Confirmed || in.ExpectedVersion < 1 {
		return NameInput{}, ErrInvalid
	}
	if in.DisplayName != nil {
		if !utf8.ValidString(*in.DisplayName) || strings.ContainsFunc(*in.DisplayName, unicode.IsControl) {
			return NameInput{}, ErrInvalid
		}
		name := strings.TrimSpace(*in.DisplayName)
		if utf8.RuneCountInString(name) > 200 {
			return NameInput{}, ErrInvalid
		}
		in.DisplayName = nil
		if name != "" {
			in.DisplayName = &name
		}
	}
	return in, nil
}
func InvalidFilter(f Filter) bool {
	if f.AccountID != "" && !ValidID(f.AccountID) {
		return true
	}
	return f.Limit < 1 || f.Limit > 100 || f.Offset < 0 || invalidSearch(f.Query) || !slices.Contains([]string{"", "all", "active", "ended", "unknown"}, f.Status) || !slices.Contains([]string{"", "next_billing", "next_billing_desc", "service", "service_desc", "updated", "updated_asc"}, f.Sort)
}
func invalidSearch(query string) bool {
	return !utf8.ValidString(query) || strings.ContainsFunc(query, unicode.IsControl) || utf8.RuneCountInString(strings.TrimSpace(query)) > 200
}
func InvalidCandidateFilter(f AnalysisFilter) bool {
	return f.Limit < 1 || f.Limit > 100 || f.Offset < 0 || f.AccountID != "" && !ValidID(f.AccountID) || f.State != "" || f.Review != "" || invalidSearch(f.Query) || !slices.Contains([]string{"", "received_desc", "received_asc", "service", "service_desc"}, f.Sort)
}
func InvalidAnalysisFilter(f AnalysisFilter) bool {
	return f.Query != "" || f.Sort != "" || f.Limit < 1 || f.Limit > 100 || f.Offset < 0 || f.AccountID != "" && !ValidID(f.AccountID) || !slices.Contains([]string{"", "all", "related", "failed", "unknown", "not_related"}, f.State) || !slices.Contains([]string{"", "all", "pending", "registered", "attention"}, f.Review) || (f.Review == "pending" || f.Review == "registered") && f.State != "related"
}
