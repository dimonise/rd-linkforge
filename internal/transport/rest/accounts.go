package rest

import (
	"net/http"
	"time"

	"github.com/skskuzan/rd-linkforge/internal/auth"
)

type credentialsRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type userResponse struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var req credentialsRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Email == "" || req.Password == "" {
		writeError(w, 400, "validation_failed", "email and password are required")
		return
	}
	user, err := s.accounts.Register(r.Context(), auth.Credentials{Email: req.Email, Password: req.Password})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 201, userResponse{ID: user.ID, Email: user.Email, CreatedAt: user.CreatedAt.UTC()})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req credentialsRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Email == "" || req.Password == "" {
		writeError(w, 400, "validation_failed", "email and password are required")
		return
	}
	token, err := s.accounts.Login(r.Context(), auth.Credentials{Email: req.Email, Password: req.Password})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, tokenResponse{AccessToken: token.Value, ExpiresIn: int64(token.ExpiresAt.Sub(s.now()) / time.Second)})
}
