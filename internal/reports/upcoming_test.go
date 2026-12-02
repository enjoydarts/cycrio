package reports

import (
	"testing"
	"time"
)

func TestUpcomingPaymentsUseJapaneseDatesAndReportRules(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	contract := func(id, day string) Contract {
		return Contract{ID: id, Service: id, Status: "active", ContractKind: "recurring", NextBillingDate: &day}
	}
	suppressed := contract("suppressed", "2026-12-03")
	suppressed.BillingDateSuppressed = true
	ended := contract("ended", "2026-12-03")
	ended.Status = "ended"
	fixed := contract("fixed", "2026-12-03")
	fixed.ContractKind = "fixed_term"
	accessEnded := contract("access-ended", "2026-12-03")
	end := "2026-12-02"
	accessEnded.AccessEndDate = &end
	contracts := []Contract{
		contract("last-included", "2026-12-31"), contract("first-excluded", "2027-01-01"),
		contract("today", "2026-12-02"), contract("overdue", "2026-12-01"),
		suppressed, ended, fixed, accessEnded,
	}
	result, err := BuildUpcomingPayments(now, 30, contracts)
	if err != nil || result.From != "2026-12-02" || result.Until != "2027-01-01" || result.Timezone != "Asia/Tokyo" {
		t.Fatalf("wrong window: %+v, %v", result, err)
	}
	if len(result.Upcoming) != 2 || result.Upcoming[0].SubscriptionID != "today" || result.Upcoming[1].SubscriptionID != "last-included" || result.Upcoming[0].Amount != nil {
		t.Fatalf("wrong upcoming payments: %+v", result.Upcoming)
	}
	for _, invalid := range []int{-1, 0, 366} {
		if _, err := BuildUpcomingPayments(now, invalid, nil); err != ErrInvalid {
			t.Fatalf("accepted %d days: %v", invalid, err)
		}
	}
}
