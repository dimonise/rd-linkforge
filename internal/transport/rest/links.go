package rest

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/skskuzan/rd-linkforge/internal/base62"
	"github.com/skskuzan/rd-linkforge/internal/click"
	"github.com/skskuzan/rd-linkforge/internal/link"
)

type createRequest struct {
	Target    string    `json:"target"`
	Alias     string    `json:"alias"`
	ExpiresAt time.Time `json:"expires_at"`
}

type linkResponse struct {
	Code      string     `json:"code"`
	Target    string     `json:"target"`
	OwnerID   string     `json:"owner_id"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type pageResponse struct {
	Items      []linkResponse `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

func toLink(l link.Link) linkResponse {
	out := linkResponse{Code: l.Code, Target: l.Target, OwnerID: l.OwnerID, CreatedAt: l.CreatedAt.UTC()}
	if !l.ExpiresAt.IsZero() {
		t := l.ExpiresAt.UTC()
		out.ExpiresAt = &t
	}
	return out
}

func (s *Server) createLink(w http.ResponseWriter, r *http.Request, owner string) {
	var req createRequest
	if !readJSON(w, r, &req) {
		return
	}
	target, err := url.Parse(req.Target)
	if err != nil || target.Hostname() == "" || (target.Scheme != "http" && target.Scheme != "https") {
		writeError(w, 400, "validation_failed", "target must be an HTTP or HTTPS URL with a host")
		return
	}
	l, err := s.links.Shorten(r.Context(), link.ShortenRequest{Target: req.Target, Alias: req.Alias, OwnerID: owner, ExpiresAt: req.ExpiresAt})
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/links/"+l.Code)
	writeJSON(w, 201, toLink(l))
}

func (s *Server) listLinks(w http.ResponseWriter, r *http.Request, owner string) {
	q := r.URL.Query()
	p := link.Page{Cursor: q.Get("cursor")}
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil {
			writeError(w, 400, "validation_failed", "limit must be an integer")
			return
		}
		p.Limit = n
	}
	p = p.Normalize()
	links, err := s.links.List(r.Context(), owner, p)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := pageResponse{Items: make([]linkResponse, 0, len(links))}
	for _, l := range links {
		out.Items = append(out.Items, toLink(l))
	}
	if len(links) == p.Limit {
		out.NextCursor = base62.Encode(links[len(links)-1].ID)
	}
	writeJSON(w, 200, out)
}

func (s *Server) ownedLink(r *http.Request, owner string) (link.Link, error) {
	l, err := s.links.Resolve(r.Context(), r.PathValue("code"))
	if err != nil {
		return link.Link{}, err
	}
	if l.OwnerID != owner {
		return link.Link{}, link.ErrForbidden
	}
	return l, nil
}
func (s *Server) getLink(w http.ResponseWriter, r *http.Request, owner string) {
	l, err := s.ownedLink(r, owner)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, toLink(l))
}
func (s *Server) deleteLink(w http.ResponseWriter, r *http.Request, owner string) {
	if err := s.links.Delete(r.Context(), owner, r.PathValue("code")); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) redirect(w http.ResponseWriter, r *http.Request) {
	l, err := s.links.Resolve(r.Context(), r.PathValue("code"))
	if err != nil {
		s.fail(w, err)
		return
	}
	// Submit is non-blocking by contract; a full queue must not affect the redirect.
	s.ingester.Submit(click.Click{Code: l.Code, At: s.now().UTC(), Referer: r.Referer(), UserAgent: r.UserAgent(), IPHash: hashIP(s.ipKey, r.RemoteAddr)})
	w.Header().Set("Cache-Control", "private, max-age=0")
	http.Redirect(w, r, l.Target, http.StatusFound)
}
