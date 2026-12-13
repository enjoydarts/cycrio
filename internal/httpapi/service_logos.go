package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/enjoydarts/cycrio/internal/database"
	"github.com/enjoydarts/cycrio/internal/externallogos"
	"github.com/enjoydarts/cycrio/internal/subscriptions"
)

type ServiceLogosService interface {
	Logo(context.Context, string, string) (externallogos.Logo, error)
	Search(context.Context, string, string) ([]externallogos.Candidate, error)
}

func WithServiceLogos(service ServiceLogosService) Option {
	return func(options *handlerOptions) { options.serviceLogos = service }
}

func registerServiceLogos(mux *http.ServeMux, service ServiceLogosService, protect protectFunc) {
	mux.HandleFunc("GET /v1/subscriptions/{id}/logo", protect(false, func(w http.ResponseWriter, r *http.Request, p database.Principal) {
		id := r.PathValue("id")
		if r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || !subscriptions.ValidID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		if service == nil {
			writeError(w, http.StatusNotFound, "not_found")
			return
		}
		logo, err := service.Logo(r.Context(), p.ID, id)
		switch {
		case errors.Is(err, externallogos.ErrNotFound), errors.Is(err, externallogos.ErrIndexing), errors.Is(err, externallogos.ErrNotConfigured):
			writeError(w, http.StatusNotFound, "not_found")
		case err != nil:
			writeError(w, http.StatusServiceUnavailable, "dependency_unavailable")
		case len(logo.Bytes) == 0 || (logo.ContentType != "image/webp" && logo.ContentType != "image/png"):
			writeError(w, http.StatusServiceUnavailable, "dependency_unavailable")
		default:
			w.Header().Set("Content-Type", logo.ContentType)
			_, _ = w.Write(logo.Bytes)
		}
	}))
	mux.HandleFunc("POST /v1/service-logos/search", protect(false, func(w http.ResponseWriter, r *http.Request, p database.Principal) {
		var body struct {
			Name string `json:"name"`
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery || readSubscriptionJSON(w, r, &body, []string{"name"}, "name") != nil {
			writeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		name := strings.TrimSpace(body.Name)
		if n := utf8.RuneCountInString(name); n < 2 || n > 120 || strings.ContainsFunc(name, unicode.IsControl) {
			writeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		if service == nil {
			writeError(w, http.StatusServiceUnavailable, "dependency_unavailable")
			return
		}
		candidates, err := service.Search(r.Context(), p.ID, name)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "dependency_unavailable")
			return
		}
		if candidates == nil {
			candidates = []externallogos.Candidate{}
		}
		writeJSON(w, http.StatusOK, struct {
			Candidates []externallogos.Candidate `json:"candidates"`
		}{candidates})
	}))
}
