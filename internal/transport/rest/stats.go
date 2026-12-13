package rest

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/skskuzan/rd-linkforge/internal/click"
)

type bucketResponse struct {
	Start  time.Time `json:"start"`
	Clicks uint64    `json:"clicks"`
}
type seriesResponse struct {
	Code        string           `json:"code"`
	Granularity string           `json:"granularity"`
	Buckets     []bucketResponse `json:"buckets"`
}
type totalResponse struct {
	Code   string `json:"code"`
	Clicks uint64 `json:"clicks"`
}
type topResponse struct {
	Items []totalResponse `json:"items"`
}

func (s *Server) window(q url.Values) (click.Window, bool) {
	to := s.now().UTC()
	var err error
	if q.Has("to") {
		to, err = time.Parse(time.RFC3339, q.Get("to"))
		if err != nil {
			return click.Window{}, false
		}
	}
	from := to.Add(-24 * time.Hour)
	if q.Has("from") {
		from, err = time.Parse(time.RFC3339, q.Get("from"))
		if err != nil {
			return click.Window{}, false
		}
	}
	return click.Window{From: from.UTC(), To: to.UTC()}, from.Before(to)
}

func (s *Server) series(w http.ResponseWriter, r *http.Request, owner string) {
	l, err := s.ownedLink(r, owner)
	if err != nil {
		s.fail(w, err)
		return
	}
	q := r.URL.Query()
	win, ok := s.window(q)
	g := click.GranularityHour
	if q.Has("granularity") {
		g = click.Granularity(q.Get("granularity"))
	}
	if !ok || (g != click.GranularityHour && g != click.GranularityDay) {
		writeError(w, 400, "validation_failed", "invalid time window or granularity")
		return
	}
	buckets, err := s.aggregator.Series(r.Context(), l.Code, win, g)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := seriesResponse{Code: l.Code, Granularity: string(g), Buckets: make([]bucketResponse, 0, len(buckets))}
	for _, b := range buckets {
		out.Buckets = append(out.Buckets, bucketResponse{Start: b.Start.UTC(), Clicks: uint64(b.Clicks)})
	}
	writeJSON(w, 200, out)
}
func (s *Server) top(w http.ResponseWriter, r *http.Request, _ string) {
	q := r.URL.Query()
	n := 10
	if q.Has("n") {
		var err error
		n, err = strconv.Atoi(q.Get("n"))
		if err != nil || n < 1 || n > 100 {
			writeError(w, 400, "validation_failed", "n must be between 1 and 100")
			return
		}
	}
	win, ok := s.window(q)
	if !ok {
		writeError(w, 400, "validation_failed", "invalid time window")
		return
	}
	totals, err := s.aggregator.Top(r.Context(), win, n)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := topResponse{Items: make([]totalResponse, 0, len(totals))}
	for _, t := range totals {
		out.Items = append(out.Items, totalResponse{Code: t.Code, Clicks: uint64(t.Clicks)})
	}
	writeJSON(w, 200, out)
}
