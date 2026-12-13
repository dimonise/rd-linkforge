package rest

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/skskuzan/rd-linkforge/internal/auth"
	"github.com/skskuzan/rd-linkforge/internal/click"
	"github.com/skskuzan/rd-linkforge/internal/link"
	"github.com/skskuzan/rd-linkforge/internal/transport"
)

var ErrStarted = errors.New("rest: server was already started")

//go:embed openapi.yaml
var openAPIDocument []byte

// Accounts implementations must support concurrent calls when used by Server.
type Accounts interface {
	Register(ctx context.Context, c auth.Credentials) (auth.User, error)
	Login(ctx context.Context, c auth.Credentials) (auth.Token, error)
}

// Option configures a Server before it starts; it must not mutate a running Server.
type Option func(*Server)

func WithVerifier(v auth.Verifier) Option {
	return func(s *Server) {
		if v != nil {
			s.verifier = v
		}
	}
}
func WithAccounts(a Accounts) Option {
	return func(s *Server) {
		if a != nil {
			s.accounts = a
		}
	}
}
func WithReadiness(check func(context.Context) error) Option {
	return func(s *Server) {
		if check != nil {
			s.ready = check
		}
	}
}
func WithIngester(i click.Ingester) Option {
	return func(s *Server) {
		if i != nil {
			s.ingester = i
		}
	}
}
func WithAggregator(a click.Aggregator) Option {
	return func(s *Server) {
		if a != nil {
			s.aggregator = a
		}
	}
}
func WithIPHashKey(key []byte) Option {
	return func(s *Server) {
		if key != nil {
			s.ipKey = append([]byte(nil), key...)
		}
	}
}
func WithClock(now func() time.Time) Option {
	return func(s *Server) {
		if now != nil {
			s.now = now
		}
	}
}
func WithLogger(l *slog.Logger) Option {
	return func(s *Server) {
		if l != nil {
			s.logger = l
		}
	}
}

// Server serves REST requests and is safe for concurrent use if its dependencies are.
type Server struct {
	mu         sync.Mutex
	addr       string
	started    bool
	stopped    bool
	httpServer *http.Server
	handler    http.Handler
	links      link.Shortener
	verifier   auth.Verifier
	accounts   Accounts
	ready      func(context.Context) error
	ingester   click.Ingester
	aggregator click.Aggregator
	ipKey      []byte
	now        func() time.Time
	logger     *slog.Logger
}

var _ transport.Server = (*Server)(nil)

func NewServer(addr string, links link.Shortener, opts ...Option) *Server {
	s := &Server{
		addr: addr, links: links,
		ready:    func(context.Context) error { return nil },
		ingester: click.NoopIngester{}, aggregator: click.NoopAggregator{},
		now: time.Now, logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ipKey: make([]byte, 32),
	}
	if _, err := rand.Read(s.ipKey); err != nil {
		panic("rest: cannot generate IP hash key")
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.handler = s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.stopped {
		return ErrStarted
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", s.addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	s.httpServer = srv
	s.addr = ln.Addr().String()
	s.started = true
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error("http serve", "error", err)
		}
	}()
	return nil
}

func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.stopped = true
	srv := s.httpServer
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	if err := srv.Shutdown(ctx); err != nil {
		if closeErr := srv.Close(); closeErr != nil {
			s.logger.Error("http close", "error", closeErr)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}
