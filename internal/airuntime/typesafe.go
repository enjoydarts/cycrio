package airuntime

import (
	"errors"
	"time"

	"github.com/enjoydarts/cycrio/internal/ai"
)

func TypeSafeOutcome(code string) bool {
	switch code {
	case "typesafe_auth", "typesafe_context_limit", "typesafe_insufficient_balance", "typesafe_invalid_request", "typesafe_rate_limited", "typesafe_redirect", "typesafe_timeout", "typesafe_unavailable":
		return true
	}
	return false
}

func TypeSafeOutcomeUnknown(code string) bool {
	return code == "typesafe_timeout" || code == "typesafe_unavailable"
}

func TypeSafeRetryAfter(err error) time.Duration {
	var providerErr *ai.Error
	if errors.As(err, &providerErr) && providerErr.Code == "typesafe_rate_limited" {
		return providerErr.RetryAfter
	}
	return 0
}
