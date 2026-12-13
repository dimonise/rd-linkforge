package rest

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/skskuzan/rd-linkforge/internal/auth"
	"github.com/skskuzan/rd-linkforge/internal/link"
)

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /readyz", s.readiness)
	mux.HandleFunc("GET /openapi.yaml", s.openapi)
	if s.accounts != nil {
		mux.HandleFunc("POST /api/v1/auth/register", s.register)
		mux.HandleFunc("POST /api/v1/auth/login", s.login)
	}
	mux.HandleFunc("POST /api/v1/links", s.authorize(s.createLink))
	mux.HandleFunc("GET /api/v1/links", s.authorize(s.listLinks))
	mux.HandleFunc("GET /api/v1/links/{code}", s.authorize(s.getLink))
	mux.HandleFunc("DELETE /api/v1/links/{code}", s.authorize(s.deleteLink))
	mux.HandleFunc("GET /api/v1/links/{code}/stats", s.authorize(s.series))
	mux.HandleFunc("GET /api/v1/stats/top", s.authorize(s.top))
	mux.HandleFunc("GET /{code}", s.redirect)
	mux.HandleFunc("/", notFound)
	// ServeMux implicitly matches HEAD against GET; the API only exposes listed methods.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			notFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "not found")
}

func (s *Server) authorize(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Fields(r.Header.Get("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || s.verifier == nil {
			writeError(w, 401, "unauthorized", "valid bearer token required")
			return
		}
		claims, err := s.verifier.Verify(r.Context(), parts[1])
		if err != nil || claims.UserID == "" {
			writeError(w, 401, "unauthorized", "valid bearer token required")
			return
		}
		next(w, r, claims.UserID)
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(w, 401, "unauthorized", "invalid email or password")
	case errors.Is(err, link.ErrEmptyTarget), errors.Is(err, link.ErrUnsupportedScheme), errors.Is(err, link.ErrInvalidAlias), errors.Is(err, link.ErrReservedAlias), errors.Is(err, link.ErrInvalidExpiry), errors.Is(err, link.ErrEmptyOwner), errors.Is(err, link.ErrInvalidCursor), errors.Is(err, auth.ErrInvalidEmail), errors.Is(err, auth.ErrInvalidPassword):
		writeError(w, 400, "validation_failed", "invalid request")
	case errors.Is(err, link.ErrNotFound):
		writeError(w, 404, "not_found", "link not found")
	case errors.Is(err, link.ErrForbidden):
		writeError(w, 403, "forbidden", "access forbidden")
	case errors.Is(err, link.ErrAliasTaken):
		writeError(w, 409, "alias_taken", "alias already taken")
	case errors.Is(err, auth.ErrEmailTaken):
		writeError(w, 409, "email_taken", "email already taken")
	case errors.Is(err, link.ErrExpired):
		writeError(w, 410, "expired", "link expired")
	default:
		s.logger.Error("internal error", "error", err)
		writeError(w, 500, "internal", "internal error")
	}
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]string{"status": "ok"})
}
func (s *Server) readiness(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.ready(ctx); err != nil {
		s.logger.Error("readiness check failed", "error", err)
		writeJSON(w, 503, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ready"})
}
func (s *Server) openapi(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	if _, err := w.Write(openAPIDocument); err != nil {
		s.logger.Debug("write OpenAPI document", "error", err)
	}
}
