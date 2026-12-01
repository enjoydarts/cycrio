package database

import (
	"testing"
	"time"
)

func TestGmailMCPQuotaFollowsPacificDaylightSaving(t *testing.T) {
	for _, tc := range []struct{ now, date, reset string }{
		{"2026-03-08T08:55:00Z", "2026-03-08", "2026-03-09T07:00:00Z"},
		{"2026-11-01T07:50:00Z", "2026-11-01", "2026-11-02T08:00:00Z"},
		{"2026-11-02T07:59:59Z", "2026-11-01", "2026-11-02T08:00:00Z"},
	} {
		now, err := time.Parse(time.RFC3339, tc.now)
		if err != nil {
			t.Fatal(err)
		}
		day, reset, err := gmailMCPQuotaDay(now)
		if err != nil || day != tc.date || reset.Format(time.RFC3339) != tc.reset {
			t.Fatal(tc, day, reset, err)
		}
	}
}
