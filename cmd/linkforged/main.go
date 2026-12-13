package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/skskuzan/rd-linkforge/internal/auth"
	"github.com/skskuzan/rd-linkforge/internal/click"
	"github.com/skskuzan/rd-linkforge/internal/config"
	"github.com/skskuzan/rd-linkforge/internal/link"
	"github.com/skskuzan/rd-linkforge/internal/store/mongodb"
	"github.com/skskuzan/rd-linkforge/internal/store/postgres"
	"github.com/skskuzan/rd-linkforge/internal/transport"
	"github.com/skskuzan/rd-linkforge/internal/transport/rest"
	"github.com/skskuzan/rd-linkforge/internal/transport/tcp"
	"github.com/skskuzan/rd-linkforge/pkg/cache"
	"github.com/skskuzan/rd-linkforge/pkg/shortid"
)

const (
	shutdownTimeout = 15 * time.Second
	cacheTTL        = 5 * time.Minute
	tokenTTL        = 15 * time.Minute
)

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

	client, err := mongo.Connect(options.Client().ApplyURI(cfg.MongoURI))
	if err != nil {
		fmt.Fprintln(stderr, "connect to mongodb: invalid connection configuration")
		return 1
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := client.Disconnect(closeCtx); err != nil {
			logger.Error("disconnect mongodb failed")
		}
	}()

	if err := client.Ping(ctx, nil); err != nil {
		fmt.Fprintln(stderr, "connect to mongodb: connection failed")
		return 1
	}

	clickStore := mongodb.NewClickStore(client.Database("linkforge"))
	if err := clickStore.EnsureIndexes(ctx); err != nil {
		fmt.Fprintln(stderr, "connect to mongodb: index initialization failed")
		return 1
	}

	lru, err := cache.NewLRU[string, link.Link](cfg.CacheSize, cache.WithTTL(cacheTTL))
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

	tokens, err := auth.NewTokens([]byte(cfg.JWTSecret), tokenTTL)
	if err != nil {
		fmt.Fprintln(stderr, "create tokens: invalid token configuration")
		return 1
	}
	accounts := auth.NewService(postgres.NewUserStore(pool), tokens)

	counters := click.NewCounters()
	pipeline := click.NewPipeline(clickStore, click.WithSink(counters))
	pipeline.Start()

	mac := hmac.New(sha256.New, []byte(cfg.JWTSecret))
	mac.Write([]byte("ip-hash"))
	ipHashKey := mac.Sum(nil)

	servers := []transport.Server{
		tcp.NewServer(cfg.TCPAddr, svc, tcp.WithLogger(logger)),
		rest.NewServer(cfg.HTTPAddr, svc,
			rest.WithVerifier(tokens),
			rest.WithAccounts(accounts),
			rest.WithIngester(pipeline),
			rest.WithAggregator(counters),
			rest.WithIPHashKey(ipHashKey),
			rest.WithLogger(logger),
			rest.WithReadiness(func(ctx context.Context) error {
				return errors.Join(pool.Ping(ctx), client.Ping(ctx, nil))
			}),
		),
	}

	shutdown := func(started []transport.Server) error {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		var err error
		for _, srv := range started {
			err = errors.Join(err, srv.Shutdown(shutdownCtx))
		}
		err = errors.Join(err, pipeline.Shutdown(shutdownCtx))
		counters.Close()
		return err
	}

	for i, srv := range servers {
		if err := srv.Start(context.Background()); err != nil {
			fmt.Fprintf(stderr, "start listener: %v\n", err)
			if err := shutdown(servers[:i]); err != nil {
				logger.Error("shutdown", "error", err)
			}
			return 1
		}
		logger.Info("listening", "addr", srv.Addr())
	}

	<-ctx.Done()

	if err := shutdown(servers); err != nil {
		logger.Error("shutdown", "error", err)
		return 1
	}
	logger.Info("stopped")
	return 0
}
