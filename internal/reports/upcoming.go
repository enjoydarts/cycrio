package reports

import "time"

const DefaultUpcomingDays = 30
const MaxUpcomingDays = 365

type UpcomingPayments struct {
	From     string `json:"from"`
	Until    string `json:"until"`
	Timezone string `json:"timezone"`
	Upcoming []Due  `json:"upcoming"`
}

// BuildUpcomingPayments uses the same next charges as the report, without
// reading the billing history. Until is an exclusive local calendar date.
func BuildUpcomingPayments(now time.Time, days int, contracts []Contract) (UpcomingPayments, error) {
	if days < 1 || days > MaxUpcomingDays {
		return UpcomingPayments{}, ErrInvalid
	}
	report, err := Build(now, "", contracts, nil)
	if err != nil {
		return UpcomingPayments{}, err
	}
	until := now.In(japaneseTime).AddDate(0, 0, days).Format(time.DateOnly)
	upcoming := report.Upcoming
	for i, due := range upcoming {
		if due.Date >= until {
			upcoming = upcoming[:i]
			break
		}
	}
	return UpcomingPayments{From: report.AsOf, Until: until, Timezone: report.Timezone, Upcoming: upcoming}, nil
}
