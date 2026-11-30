package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/skskuzan/rd-linkforge/internal/config"
	"github.com/skskuzan/rd-linkforge/internal/link"
	"github.com/skskuzan/rd-linkforge/internal/store/postgres"
	"github.com/skskuzan/rd-linkforge/internal/transport"
	"github.com/skskuzan/rd-linkforge/internal/transport/tcp"
	"github.com/skskuzan/rd-linkforge/pkg/cache"
	"github.com/skskuzan/rd-linkforge/pkg/shortid"
)

const shutdownTimeout = 15 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)

	code := run(ctx, os.Args[1:], os.LookupEnv, os.Stderr)

	stop()
	os.Exit(code)
}

func run(
	ctx context.Context,
	args []string,
	env func(string) (string, bool),
	stderr io.Writer,
) int {
	if env == nil {
		env = os.LookupEnv
	}

	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: linkforged")
		return 2
	}

	levelName, ok := env("LF_LOG_LEVEL")
	if !ok || strings.TrimSpace(levelName) == "" {
		levelName = "info"
	}

	level, err := config.ParseLevel(levelName)
	if err != nil {
		fmt.Fprintf(stderr, "invalid LF_LOG_LEVEL: %v\n", err)
		fmt.Fprintln(stderr, "usage: linkforged")
		return 2
	}

	logger := slog.New(slog.NewJSONHandler(
		stderr,
		&slog.HandlerOptions{Level: level},
	))

	cfg, err := config.NewEnvLoader(env).Load(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "invalid configuration: %v\n", err)
		return 1
	}

	pool, err := pgxpool.New(ctx, cfg.PGDSN)
	if err != nil {
		fmt.Fprintln(stderr, "connect to postgres: invalid connection configuration")
		return 1
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		fmt.Fprintln(stderr, "connect to postgres: connection failed")
		return 1
	}

	if err := postgres.Migrate(ctx, pool); err != nil {
		fmt.Fprintln(stderr, "migrate: database schema initialization failed")
		return 1
	}

	lru, err := cache.NewLRU[string, link.Link](cfg.CacheSize)
	if err != nil {
		fmt.Fprintf(stderr, "create cache: %v\n", err)
		return 1
	}

	svc := link.NewService(
		postgres.NewLinkStore(pool),
		link.WithCache(lru),
		link.WithCodeGenerator(
			shortid.NewCodeGenerator(rand.Reader),
		),
	)

	var srv transport.Server = tcp.NewServer(
		cfg.TCPAddr,
		svc,
		tcp.WithLogger(logger),
	)

	return runResolver(ctx, srv, logger, stderr)
}

func runResolver(
	ctx context.Context,
	srv transport.Server,
	logger *slog.Logger,
	stderr io.Writer,
) int {
	if err := srv.Start(context.Background()); err != nil {
		fmt.Fprintf(stderr, "start resolver: %v\n", err)
		return 1
	}

	logger.Info("resolver started",
		"addr", srv.Addr(),
	)

	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		shutdownTimeout,
	)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("shutdown resolver", "error", err)
		return 1
	}

	logger.Info("resolver stopped")
	return 0
}
