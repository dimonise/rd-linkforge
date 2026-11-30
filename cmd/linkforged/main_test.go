package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/skskuzan/rd-linkforge/internal/link"
	"github.com/skskuzan/rd-linkforge/internal/store/postgres"
	"github.com/skskuzan/rd-linkforge/internal/transport"
	"github.com/skskuzan/rd-linkforge/internal/transport/tcp"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func testEnv(t *testing.T, overrides map[string]string) func(string) (string, bool) {
	t.Helper()

	values := map[string]string{
		"LF_PG_DSN":     "unused",
		"LF_MONGO_URI":  "unused",
		"LF_JWT_SECRET": testSecret,
		"LF_TCP_ADDR":   "127.0.0.1:7070",
	}

	for key, value := range overrides {
		values[key] = value
	}

	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func testPostgres(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()

	dsn := strings.TrimSpace(os.Getenv("LF_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("LF_TEST_PG_DSN is not set")
	}

	ctx := context.Background()

	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("create postgres pool failed")
	}
	t.Cleanup(admin.Close)

	schema := "test_" + strings.ToLower(rand.Text())
	identifier := pgx.Identifier{schema}.Sanitize()

	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal("create test schema failed")
	}

	t.Cleanup(func() {
		if _, err := admin.Exec(
			context.Background(),
			"DROP SCHEMA "+identifier+" CASCADE",
		); err != nil {
			t.Error("drop test schema failed")
		}
	})

	if strings.HasPrefix(dsn, "postgres://") ||
		strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal("invalid test DSN")
		}

		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		dsn = u.String()
	} else {
		dsn += " search_path=" + schema
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("create test pool failed")
	}
	t.Cleanup(pool.Close)

	if err := postgres.Migrate(ctx, pool); err != nil {
		t.Fatal("migrate test schema failed")
	}

	return dsn, pool
}

func testFreeAddress(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	addr := ln.Addr().String()

	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}

	return addr
}

func TestRunFailures(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		overrides map[string]string
		wantCode  int
		wantText  string
	}{
		{
			name:     "unexpected argument",
			args:     []string{"extra"},
			wantCode: 2,
			wantText: "usage:",
		},
		{
			name:     "removed db flag",
			args:     []string{"-db", "links.jsonl"},
			wantCode: 2,
			wantText: "usage:",
		},
		{
			name:     "unknown flag",
			args:     []string{"-unknown"},
			wantCode: 2,
			wantText: "usage:",
		},
		{
			name:      "invalid log level",
			overrides: map[string]string{"LF_LOG_LEVEL": "invalid"},
			wantCode:  2,
			wantText:  "invalid LF_LOG_LEVEL",
		},
		{
			name:      "invalid configuration",
			overrides: map[string]string{"LF_PG_DSN": ""},
			wantCode:  1,
			wantText:  "invalid configuration:",
		},
		{
			name: "postgres unavailable",
			overrides: map[string]string{
				"LF_PG_DSN": "postgres://postgres:secret@127.0.0.1:1/x?connect_timeout=1",
			},
			wantCode: 1,
			wantText: "connect to postgres:",
		},
		{
			name: "invalid postgres DSN",
			overrides: map[string]string{
				"LF_PG_DSN": "postgres://user:invalid-password@localhost:invalid/db",
			},
			wantCode: 1,
			wantText: "connect to postgres:",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer

			code := run(
				context.Background(),
				tc.args,
				testEnv(t, tc.overrides),
				&stderr,
			)

			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d", code, tc.wantCode)
			}

			output := stderr.String()

			if !strings.Contains(output, tc.wantText) {
				t.Errorf("stderr = %q, want %q", output, tc.wantText)
			}

			for _, secret := range []string{
				testSecret,
				"postgres://",
				"mongodb://",
				"secret@",
				"invalid-password",
			} {
				if strings.Contains(output, secret) {
					t.Error("credentials leaked into stderr")
				}
			}

			if tc.name == "postgres unavailable" &&
				strings.Contains(output, "secret") {
				t.Error("database password leaked")
			}
		})
	}
}

func TestRunInvalidSecretRedaction(t *testing.T) {
	credentials := map[string]string{
		"LF_PG_DSN":     "postgres://user:pg-test-password@localhost/test",
		"LF_MONGO_URI":  "mongodb://user:mongo-test-password@localhost:27017",
		"LF_JWT_SECRET": "short-secret",
	}

	var stderr bytes.Buffer

	code := run(
		context.Background(),
		nil,
		testEnv(t, credentials),
		&stderr,
	)

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}

	if !strings.Contains(stderr.String(), "invalid configuration:") {
		t.Error("expected configuration error")
	}

	for key, value := range credentials {
		if strings.Contains(stderr.String(), value) {
			t.Errorf("%s leaked into stderr", key)
		}
	}

	for _, password := range []string{
		"pg-test-password",
		"mongo-test-password",
	} {
		if strings.Contains(stderr.String(), password) {
			t.Error("database password leaked into stderr")
		}
	}
}

type observedLog struct {
	mu      sync.Mutex
	buffer  bytes.Buffer
	once    sync.Once
	started chan struct{}
}

func (w *observedLog) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	n, err := w.buffer.Write(p)

	if bytes.Contains(w.buffer.Bytes(), []byte(`"msg":"resolver started"`)) {
		w.once.Do(func() {
			close(w.started)
		})
	}

	return n, err
}

func (w *observedLog) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.buffer.String()
}

func testStartedAddress(t *testing.T, logs string) string {
	t.Helper()

	for _, line := range strings.Split(logs, "\n") {
		var entry struct {
			Msg  string `json:"msg"`
			Addr string `json:"addr"`
		}

		if err := json.Unmarshal([]byte(line), &entry); err == nil &&
			entry.Msg == "resolver started" {
			return entry.Addr
		}
	}

	t.Fatal("resolver started log not found")
	return ""
}

func TestRunLifecycle(t *testing.T) {
	dsn, pool := testPostgres(t)

	st := postgres.NewLinkStore(pool)
	now := time.Now().UTC()

	created, err := st.Create(
		context.Background(),
		link.Link{
			Code:      "hello1",
			Target:    "https://go.dev",
			OwnerID:   "u1",
			CreatedAt: now,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.Create(
		context.Background(),
		link.Link{
			Code:      "old",
			Target:    "https://old.example",
			OwnerID:   "u1",
			CreatedAt: now.Add(-2 * time.Hour),
			ExpiresAt: now.Add(-time.Hour),
		},
	); err != nil {
		t.Fatal(err)
	}

	env := testEnv(t, map[string]string{
		"LF_PG_DSN":   dsn,
		"LF_TCP_ADDR": testFreeAddress(t),
	})

	ctx, cancel := context.WithCancel(context.Background())

	logs := &observedLog{
		started: make(chan struct{}),
	}

	done := make(chan int, 1)
	finished := make(chan struct{})

	go func() {
		defer close(finished)

		done <- run(ctx, nil, env, logs)
	}()

	defer func() {
		cancel()

		select {
		case <-finished:
		case <-time.After(20 * time.Second):
			t.Error("server did not terminate")
		}
	}()

	select {
	case <-logs.started:
	case code := <-done:
		t.Fatalf("server exited early: %d, logs: %s",
			code, logs.String())
	case <-time.After(5 * time.Second):
		t.Fatal("server startup timeout")
	}

	addr := testStartedAddress(t, logs.String())

	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(
		time.Now().Add(5 * time.Second),
	); err != nil {
		t.Fatal(err)
	}

	reader := bufio.NewReader(conn)

	query := func(request, want string) {
		t.Helper()

		if _, err := io.WriteString(conn, request+"\n"); err != nil {
			t.Fatal(err)
		}

		got, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}

		if got != want {
			t.Fatalf("%q: got %q, want %q",
				request, got, want)
		}
	}

	query("RESOLVE hello1", "OK https://go.dev\n")

	// Removing the database row proves that the next response comes from cache.
	if err := st.Delete(
		context.Background(),
		created.ID,
	); err != nil {
		t.Fatal(err)
	}

	query("RESOLVE hello1", "OK https://go.dev\n")
	query("RESOLVE missing", "ERR not_found\n")
	query("RESOLVE old", "ERR not_found\n")
	query("PING", "PONG\n")

	cancel()

	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit code = %d, logs = %s",
				code, logs.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timeout")
	}

	if !strings.Contains(logs.String(), "resolver stopped") {
		t.Error("resolver stopped log not found")
	}

	if err := conn.SetReadDeadline(
		time.Now().Add(time.Second),
	); err != nil {
		t.Fatal(err)
	}

	if _, err := reader.ReadString('\n'); err == nil {
		t.Error("connection remained open after shutdown")
	}

	extraConn, err := net.DialTimeout(
		"tcp",
		addr,
		200*time.Millisecond,
	)
	if err == nil {
		extraConn.Close()
		t.Error("server still accepts connections")
	}
}

type blockingResolver struct {
	entered chan struct{}
	release chan struct{}
}

func (r *blockingResolver) Resolve(
	ctx context.Context,
	code string,
) (link.Link, error) {
	close(r.entered)

	select {
	case <-ctx.Done():
		return link.Link{}, ctx.Err()

	case <-r.release:
		if err := ctx.Err(); err != nil {
			return link.Link{}, err
		}

		return link.Link{
			Code:   code,
			Target: "https://go.dev",
		}, nil
	}
}

type observedShutdownServer struct {
	transport.Server
	shutdownStarted chan struct{}
}

func (s *observedShutdownServer) Shutdown(ctx context.Context) error {
	close(s.shutdownStarted)
	return s.Server.Shutdown(ctx)
}

func TestRunInFlightResolveDuringShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resolver := &blockingResolver{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}

	var releaseOnce sync.Once

	release := func() {
		releaseOnce.Do(func() {
			close(resolver.release)
		})
	}
	defer release()

	srv := &observedShutdownServer{
		Server: tcp.NewServer(
			"127.0.0.1:0",
			resolver,
		),
		shutdownStarted: make(chan struct{}),
	}

	logs := &observedLog{
		started: make(chan struct{}),
	}

	logger := slog.New(slog.NewJSONHandler(logs, nil))
	done := make(chan int, 1)

	go func() {
		done <- runResolver(ctx, srv, logger, logs)
	}()

	select {
	case <-logs.started:
	case code := <-done:
		t.Fatalf("server exited early: %d", code)
	case <-time.After(5 * time.Second):
		t.Fatal("server startup timeout")
	}

	conn, err := net.DialTimeout(
		"tcp",
		srv.Addr(),
		time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(
		time.Now().Add(5 * time.Second),
	); err != nil {
		t.Fatal(err)
	}

	if _, err := io.WriteString(conn, "RESOLVE abc\n"); err != nil {
		t.Fatal(err)
	}

	select {
	case <-resolver.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Resolve did not start")
	}

	cancel()

	select {
	case <-srv.shutdownStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not start")
	}

	release()

	response, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}

	if response != "OK https://go.dev\n" {
		t.Errorf("response = %q, want successful Resolve", response)
	}

	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timeout")
	}
}

func TestRunResolverBusyAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	resolver := &blockingResolver{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}

	srv := tcp.NewServer(ln.Addr().String(), resolver)

	var stderr bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&stderr, nil))

	code := runResolver(
		context.Background(),
		srv,
		logger,
		&stderr,
	)

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}

	if !strings.Contains(stderr.String(), "start resolver:") {
		t.Error("expected resolver startup error")
	}
}
