package servicelogos

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestResolveMatchesWeb(t *testing.T) {
	data, err := os.ReadFile("../../web/src/lib/service-logo-parity.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string
		Path string
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		if got := Resolve(tc.Name); got != tc.Path {
			t.Errorf("Resolve(%q) = %q, want %q", tc.Name, got, tc.Path)
		}
	}
}

func TestResolveLimitsNameLength(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{strings.Repeat("界", 502) + " (YouTube)", "/service-logos/youtube.svg"},
		{strings.Repeat("界", 503) + " (YouTube)", ""},
		{strings.Repeat("🎧", 251) + " (YouTube)", "/service-logos/youtube.svg"},
		{strings.Repeat("🎧", 252) + " (YouTube)", ""},
	} {
		if got := Resolve(tc.name); got != tc.want {
			t.Errorf("Resolve received a %d-byte name and returned %q, want %q", len(tc.name), got, tc.want)
		}
	}
}
