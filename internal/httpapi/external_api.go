package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/enjoydarts/cycrio/internal/apitokens"
	"github.com/enjoydarts/cycrio/internal/database"
	"github.com/enjoydarts/cycrio/internal/reports"
	"github.com/enjoydarts/cycrio/internal/servicelogos"
)

type APITokenService interface {
	List(context.Context, string) ([]apitokens.Token, error)
	Issue(context.Context, string, string) (apitokens.Issued, error)
	Revoke(context.Context, string, string) error
	Authenticate(context.Context, string) (string, error)
}

type UpcomingPaymentsService interface {
	Upcoming(context.Context, string, int) (reports.UpcomingPayments, error)
}

func WithExternalAPI(tokens APITokenService, payments UpcomingPaymentsService) Option {
	return func(o *handlerOptions) {
		o.apiTokens = tokens
		o.upcomingPayments = payments
	}
}

func registerAPITokens(mux *http.ServeMux, service APITokenService, protect protectFunc) {
	register := func(pattern string, allowBody bool, handler func(http.ResponseWriter, *http.Request, string)) {
		mux.HandleFunc(pattern, protect(false, func(w http.ResponseWriter, r *http.Request, p database.Principal) {
			if r.URL.RawQuery != "" || r.URL.ForceQuery || !allowBody && r.ContentLength != 0 {
				writeError(w, http.StatusBadRequest, "invalid_request")
				return
			}
			if service == nil {
				writeError(w, http.StatusServiceUnavailable, "dependency_unavailable")
				return
			}
			handler(w, r, p.ID)
		}))
	}
	register("GET /v1/api-tokens", false, func(w http.ResponseWriter, r *http.Request, owner string) {
		tokens, err := service.List(r.Context(), owner)
		if err != nil {
			writeAPITokenError(w, err)
			return
		}
		if tokens == nil {
			tokens = []apitokens.Token{}
		}
		writeJSON(w, http.StatusOK, struct {
			Tokens []apitokens.Token `json:"tokens"`
		}{tokens})
	})
	register("POST /v1/api-tokens", true, func(w http.ResponseWriter, r *http.Request, owner string) {
		var in struct {
			Name string `json:"name"`
		}
		if err := readBoundedJSON(w, r, &in, 4<<10, "name"); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		issued, err := service.Issue(r.Context(), owner, in.Name)
		if err != nil {
			writeAPITokenError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, issued)
	})
	register("DELETE /v1/api-tokens/{id}", false, func(w http.ResponseWriter, r *http.Request, owner string) {
		if err := service.Revoke(r.Context(), owner, r.PathValue("id")); err != nil {
			writeAPITokenError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

type upcomingPayment struct {
	reports.Due
	LogoURL *string `json:"logo_url"`
}

func registerExternalUpcoming(mux *http.ServeMux, tokens APITokenService, payments UpcomingPaymentsService, webOrigin string) {
	mux.HandleFunc("GET /v1/external/subscriptions/upcoming", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Fields(r.Header.Get("Authorization"))
		if len(r.Header.Values("Authorization")) != 1 || len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || len(parts[1]) > 128 {
			writeExternalUnauthorized(w)
			return
		}
		if tokens == nil || payments == nil {
			writeError(w, http.StatusServiceUnavailable, "dependency_unavailable")
			return
		}
		owner, err := tokens.Authenticate(r.Context(), parts[1])
		if err != nil {
			if errors.Is(err, apitokens.ErrUnauthorized) {
				writeExternalUnauthorized(w)
				return
			}
			writeAPITokenError(w, err)
			return
		}
		days, err := readUpcomingDays(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		result, err := payments.Upcoming(r.Context(), owner, days)
		if errors.Is(err, reports.ErrNotFound) {
			writeExternalUnauthorized(w)
			return
		}
		if err != nil {
			recordTelemetryError(w, err)
			writeError(w, http.StatusServiceUnavailable, "dependency_unavailable")
			return
		}
		upcoming := make([]upcomingPayment, 0, len(result.Upcoming))
		for _, due := range result.Upcoming {
			entry := upcomingPayment{Due: due}
			if path := servicelogos.Resolve(due.Service); path != "" && webOrigin != "" {
				logoURL := webOrigin + path
				entry.LogoURL = &logoURL
			}
			upcoming = append(upcoming, entry)
		}
		writeJSON(w, http.StatusOK, struct {
			From     string            `json:"from"`
			Until    string            `json:"until"`
			Timezone string            `json:"timezone"`
			Upcoming []upcomingPayment `json:"upcoming"`
		}{result.From, result.Until, result.Timezone, upcoming})
	})
}

func readUpcomingDays(r *http.Request) (int, error) {
	if r.ContentLength != 0 || r.URL.ForceQuery && r.URL.RawQuery == "" {
		return 0, reports.ErrInvalid
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, reports.ErrInvalid
	}
	if len(query) == 0 {
		return reports.DefaultUpcomingDays, nil
	}
	if len(query) != 1 || len(query["days"]) != 1 {
		return 0, reports.ErrInvalid
	}
	value := query.Get("days")
	days, err := strconv.Atoi(value)
	if err != nil || days < 1 || days > reports.MaxUpcomingDays || strconv.Itoa(days) != value {
		return 0, reports.ErrInvalid
	}
	return days, nil
}

func writeExternalUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="Cycrio API"`)
	writeError(w, http.StatusUnauthorized, "authentication_required")
}

func writeAPITokenError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, apitokens.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_request")
	case errors.Is(err, apitokens.ErrUnauthorized):
		writeError(w, http.StatusForbidden, "access_denied")
	default:
		recordTelemetryError(w, err)
		writeError(w, http.StatusServiceUnavailable, "dependency_unavailable")
	}
}
