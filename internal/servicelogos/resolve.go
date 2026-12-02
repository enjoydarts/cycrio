// Package servicelogos resolves names to locally hosted service logo assets.
package servicelogos

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

const maxNameLength = 512

// Regenerate with make generate-service-logo-index.
//
//go:embed index.generated.json
var indexJSON []byte

type logoRule struct {
	Pattern        *regexp.Regexp `json:"pattern"`
	Path           string         `json:"path"`
	ExcludeSchemes bool           `json:"excludeSchemes"`
}

type logoIndex struct {
	Names        map[string]string     `json:"names"`
	Domains      map[string]string     `json:"domains"`
	PathsByHost  map[string][]logoRule `json:"pathsByHost"`
	SpecialNames []logoRule            `json:"specialNames"`
	PlanSuffix   *regexp.Regexp        `json:"planSuffix"`
	SchemeURL    *regexp.Regexp        `json:"schemeURL"`
	BareURL      *regexp.Regexp        `json:"bareURL"`
	URLScheme    *regexp.Regexp        `json:"urlScheme"`
}

var index = loadIndex()

func loadIndex() logoIndex {
	var index logoIndex
	if err := json.Unmarshal(indexJSON, &index); err != nil {
		panic("invalid generated service logo index: " + err.Error())
	}
	return index
}

// Resolve returns a catalog asset path for a recognized name or an empty string.
func Resolve(name string) string {
	if len(name) > maxNameLength*utf8.UTFMax || utf16Length(name) > maxNameLength {
		return ""
	}
	value := strings.TrimFunc(name, func(r rune) bool {
		return r == '\uFEFF' || (r != '\u0085' && unicode.IsSpace(r))
	})
	if value == "" {
		return ""
	}
	if index.SchemeURL.MatchString(value) || index.BareURL.MatchString(value) {
		return resolveURL(value)
	}

	normalized := norm.NFKC.String(value)
	for _, rule := range index.SpecialNames {
		if (!rule.ExcludeSchemes || !index.URLScheme.MatchString(value)) && rule.Pattern.MatchString(normalized) {
			return rule.Path
		}
	}
	key := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return r
		}
		return -1
	}, cases.Lower(language.Und).String(normalized))
	if path := index.Names[key]; path != "" {
		return path
	}

	// Work backward over UTF-8 boundaries while keeping the Web resolver's
	// minimum of three UTF-16 code units for a brand followed by a plan.
	for end, units := len(key), utf16Length(key); units > 3; {
		last, width := utf8.DecodeLastRuneInString(key[:end])
		end -= width
		units -= utf16.RuneLen(last)
		if units >= 3 {
			if path := index.Names[key[:end]]; path != "" && index.PlanSuffix.MatchString(key[end:]) {
				return path
			}
		}
	}
	return ""
}

func resolveURL(value string) string {
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	if parsed.User != nil {
		password, _ := parsed.User.Password()
		if parsed.User.Username() != "" || password != "" {
			return ""
		}
	}
	if port := parsed.Port(); port != "" {
		defaultPort := "443"
		if parsed.Scheme == "http" {
			defaultPort = "80"
		}
		if strings.TrimLeft(port, "0") != defaultPort {
			return ""
		}
	}

	host, err := idna.Lookup.ToASCII(parsed.Hostname())
	if err != nil {
		return ""
	}
	host = strings.TrimPrefix(strings.ToLower(host), "www.")
	path := normalizeURLPath(parsed.EscapedPath())
	for _, rule := range index.PathsByHost[host] {
		if rule.Pattern.MatchString(path) {
			return rule.Path
		}
	}
	return index.Domains[host]
}

// Match the browser's removal of dot segments while preserving escaped
// separators and repeated slashes for the product path rules.
func normalizeURLPath(escaped string) string {
	segments := strings.Split(strings.TrimPrefix(escaped, "/"), "/")
	path := segments[:0]
	for i, segment := range segments {
		switch strings.ToLower(segment) {
		case ".", "%2e":
		case "..", ".%2e", "%2e.", "%2e%2e":
			if len(path) > 0 {
				path = path[:len(path)-1]
			}
		default:
			path = append(path, segment)
			continue
		}
		if i == len(segments)-1 {
			path = append(path, "")
		}
	}
	return "/" + strings.Join(path, "/")
}

func utf16Length(value string) int {
	length := 0
	for _, r := range value {
		length += utf16.RuneLen(r)
	}
	return length
}
