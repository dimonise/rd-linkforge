# Linkforge

Linkforge is a URL shortener project written in Go.

It supports Base62 encoding and decoding, link creation and validation,
in-memory and PostgreSQL storage, MongoDB click storage, caching,
click analytics, a TCP resolver, and an operator CLI.

Build:

```bash
go build ./...
```

## Shortener Service

The Shortener service provides operations for creating, resolving,
listing, and deleting short links.

It supports custom aliases, link expiration, and cursor-based pagination.
Links are stored using the Store interface with in-memory and PostgreSQL
implementations.

The PostgreSQL implementation assigns link IDs in the database.
The concurrency-safe CodeGenerator generates short Base62 codes.

The resolver service uses a concurrency-safe LRU cache to reduce storage lookups.

## Databases

PostgreSQL stores links and user accounts as the persistent source of truth.
MongoDB stores append-only click events with automatic expiration after 90 days.
- `users`: UUID primary key and unique index on `lower(email)`.
- `links`: bigint primary key, unique `code`, and composite index on `(owner_id, id)`.
- MongoDB `clicks`: composite index on `(code, ts)` and a 90-day TTL index on `ts`.
```bash
docker compose up -d --wait postgres mongo
export LF_TEST_PG_DSN=postgres://postgres:linkforge@localhost:5432/linkforge
export LF_TEST_MONGO_URI=mongodb://localhost:27017
go test -race -cover ./...
docker compose up -d --build --wait
```

## Testing

Run all tests:

```bash
go test ./...
```

Run race detection:

```bash
go test -race ./...
```

Run tests with coverage:

```bash
go test -cover ./...
```

Run tests in the separate reusable library module:

```bash
cd pkg
go test -race ./...
```

Database integration tests are skipped when `LF_TEST_PG_DSN`
or `LF_TEST_MONGO_URI` is not set.

With both databases running, all integration tests must pass.

The PostgreSQL and MongoDB integration tests use dedicated test data
and must not be run against production databases.

## Layout

```
cmd/
  linkforged/               TCP resolver service                        M6 / M7
  linkctl/                  operator CLI: import, export, config,       M3 / M6
                            version, resolve

pkg/                        reusable libraries — a separate Go module
  shortid/  Generator       code generator interface                    M4
            CodeGenerator   concurrency-safe random Base62 codes       M4 / M7
  cache/    Cache[K,V]       generic cache interface                     M4
            LRU[K,V]        concurrency-safe least-recently-used cache M4 / M5
  trie/     Trie            prefix tree for autocomplete               M4
  topk/     TopK            top-N ranking using a min-heap             M4

internal/                   application code
  base62/                   base62 encode/decode                       M1
  store/                    in-memory link store                       M1
    postgres/               PostgreSQL link and user stores            M7
      schema.sql            database tables and indexes                M7
    mongodb/                MongoDB click store                        M7
  link/     Store           link persistence contract                  M1 / M7
            Shortener       domain service behind every transport      M2
            CodeGenerator   short code generation contract             M7
  linkio/                   JSONL and CSV import/export                 M3
  click/    Ingester        non-blocking submission from the hot path  M5
            Store           append-only raw event persistence          M7
            Aggregator      time series and top-N queries              M5
            Publisher       fan-out to live WebSocket subscribers      M9
  auth/     Issuer          access token minting                       M9
            Verifier        token validation for middleware            M9
            UserStore       account persistence                        M7
  transport/
            Server          uniform listener lifecycle                 M6 / M8
    tcp/                    concurrent TCP resolver                    M6
  config/   Loader          environment-only configuration             M3
  observability/Metrics     counters and histograms                    M10

Dockerfile                  multi-stage non-root Docker image          M6
.dockerignore               Docker build context exclusions            M6
compose.yaml                PostgreSQL, MongoDB and application        M7
```

The `pkg/` tree is a second module so that reusable libraries stay free
of any dependency on application code; `go.work` ties the two together
for local development.

## Design rules

These hold for every milestone.

1. **Interfaces are declared by the consumer.** `link.Store` lives in
   `internal/link` because the shortener is what needs it — not beside
   any implementation. Constructors return concrete types.
2. **The dependency arrow points inwards.** Domain packages may not
   import transport packages, storage implementations, or database drivers.
3. **Analytics never blocks a redirect.** `Ingester.Submit` drops events
   under saturation rather than applying backpressure.
4. **Every listener shares one lifecycle contract**, which is what makes
   a single coordinated graceful shutdown possible.
5. **Database constraints enforce uniqueness.** PostgreSQL unique indexes
   resolve concurrent attempts to create the same code or email.

## Working on it

```bash
make
make build
make test
make cover
make bench
```

Requires Go 1.25+. Linting uses
[golangci-lint](https://golangci-lint.run).

The project uses a Go workspace with two modules.
The root module contains the PostgreSQL and MongoDB drivers.
The `pkg` module depends only on the standard library.

Do not run `go mod tidy` in the root module for the current workspace layout.

## Milestones

| # | Lessons | Scope |
|---|---|---|
| M0 | 1 | Toolchain, module layout, CI |
| M1 | 2–3 | base62 codec, `Link` model, in-memory store |
| M2 | 4–5 | Methods, interfaces, generics, error values |
| M3 | 6–7 | Files and `context`, CLI, `slog`, tests |
| M4 | 8–9 | Own hash table, LRU, trie, top-N heap |
| M5 | 10–11 | Ingestion pipeline, worker pool, synchronisation |
| M6 | 12–13 | TCP resolver, graceful shutdown, Docker |
| M7 | 14 | PostgreSQL and MongoDB stores |
| M8 | 15–16 | `net/http` first, then a framework; REST and Swagger |
| M9 | 17–19 | Validation, JWT and middleware, WebSockets |
| M10 | 20–21 | Production hardening and project defence |

## Configuration

Linkforge reads configuration from environment variables.

| Variable | Default | Description |
|---|---|---|
| `LF_HTTP_ADDR` | `:8080` | HTTP server address |
| `LF_ADMIN_ADDR` | `127.0.0.1:6060` | Admin server address |
| `LF_TCP_ADDR` | `:7070` | TCP server address |
| `LF_PG_DSN` | Required | PostgreSQL connection string |
| `LF_MONGO_URI` | Required | MongoDB connection URI |
| `LF_JWT_SECRET` | Required | JWT secret (minimum 32 bytes) |
| `LF_CACHE_SIZE` | `100000` | Cache size (positive integer) |
| `LF_LOG_LEVEL` | `info` | Logging level: debug, info, warn, error |
| `LF_TEST_PG_DSN` | Optional | PostgreSQL integration test connection string |
| `LF_TEST_MONGO_URI` | Optional | MongoDB integration test connection URI |

Configuration is validated at startup. Credentials must not appear in logs.

The TCP resolver currently uses PostgreSQL only.
MongoDB configuration is required, but click ingestion will be connected
to MongoDB in M8.

## CLI usage

The `linkctl` command supports `import`, `export`, `config`, `version`,
and `resolve`.

The import and export commands continue to use JSONL files independently
of the PostgreSQL-backed TCP resolver.

### Import links

Create a text file `urls.txt`:

```text
https://example.com
https://go.dev
```

Import the URLs into a JSON Lines file:

```bash
go run ./cmd/linkctl import -in urls.txt -db links.jsonl
```

Expected output:

```text
imported: 2
skipped: 0
```

### Export links

Export the saved links to CSV:

```bash
go run ./cmd/linkctl export -db links.jsonl -out links.csv
```

Or print CSV to standard output:

```bash
go run ./cmd/linkctl export -db links.jsonl
```

### Validate configuration

```bash
go run ./cmd/linkctl config
```

The command requires `LF_PG_DSN`, `LF_MONGO_URI`, and `LF_JWT_SECRET`.

## TCP resolver and Docker

| Request | Response |
|---|---|
| `PING` | `PONG` |
| `RESOLVE <code>` | `OK <target URL>` or `ERR not_found` |
| `QUIT` | No response; connection closes |

Start PostgreSQL, MongoDB and the TCP resolver:

```bash
docker compose up -d --build --wait
```

Check application logs:

```bash
docker compose logs app
```

The resolver applies the PostgreSQL schema at startup.
The service does not accept command-line arguments.

Insert a test link:

```bash
docker compose exec postgres psql -U postgres -d linkforge -c "INSERT INTO links (code, target_url, owner_id) VALUES ('hello1', 'https://go.dev', 'u1')"
```

Resolve the link:

```bash
go run ./cmd/linkctl resolve hello1
```

Expected output:

```text
https://go.dev
```

Restart the resolver and verify that the link remains available:

```bash
docker compose restart app
go run ./cmd/linkctl resolve hello1
```

Links persist in PostgreSQL independently of the application process.

Stop the resolver:

```bash
docker compose stop app
docker compose logs app
```

SIGTERM and SIGINT initiate graceful shutdown.
The server stops accepting new connections and wakes idle clients.
Commands already being processed are allowed to finish within the
15-second application shutdown timeout.
If the deadline expires, remaining connections are closed.

Remove the local environment and its database volumes:

```bash
docker compose down -v
```

Warning: this command deletes the local database data.

The credentials in `compose.yaml` are intended for local development
and integration testing only.

## Complexity

| Structure | Operation | Average | Worst |
|-----------|-----------|---------|-------|
| LRU | Get | O(1) | O(n) |
| LRU | Put | O(1) | O(n) |
| Trie | Insert | O(L) | O(L) |
| Trie | WithPrefix | O(L + k × M) | O(L + n × M) |
| TopK | Add | O(log N) | O(log N) |
| TopK | Result | O(N log N) | O(N log N) |

Here, n is the number of stored elements, L is the word or prefix length,
k is the number of returned words, M is the maximum length of a returned
suffix, and N is the heap capacity.

LRU.Get remains O(1) on average because the map provides direct access
to the list element. The doubly linked list allows moving that element
to the front in constant time without searching or shifting elements.

## Benchmarks

Environment: Windows, amd64, Intel Core i5-12400F.

| Benchmark | Time | Memory | Allocations |
|-----------|------|--------|-------------|
| BenchmarkLRUGetHit | 11.06 ns/op | 0 B/op | 0 allocs/op |
| BenchmarkTrieWithPrefix | 12699 ns/op | 680 B/op | 17 allocs/op |

The LRU cache hit requires no heap allocations, while trie prefix search
allocates memory for the resulting words.

Command:

```bash
go test ./pkg/cache ./pkg/trie -run=none -bench=Benchmark -benchmem -count=1
```

## Concurrency

The Counters data is owned by a single goroutine, which processes
requests received through a channel.

Other goroutines communicate with the owner by sending batches and
queries through this channel.

Pipeline uses sync.RWMutex to protect its lifecycle state and prevent
sending to a closed queue.

Submit uses a read lock because multiple submissions can happen
concurrently without changing the lifecycle state.

Shutdown obtains the write lock, stops accepting clicks, and closes
the queue.

Workers drain the remaining clicks, flush their batches to the store,
and then exit.

Shutdown waits for all workers to finish or cancels the pipeline context
when its deadline expires.

The TCP resolver handles each client connection in a separate goroutine.
A mutex protects connection tracking and coordinates graceful shutdown.

Idle connections have read deadlines, while active commands are
allowed to finish.

The resolver uses the concurrency-safe LRU cache for repeated link lookups.

The CodeGenerator uses a mutex to protect its random reader and counter.

Service supports concurrent Shorten calls when a CodeGenerator is
configured and its dependencies are safe for concurrent use.
Link IDs are assigned by PostgreSQL instead of an in-memory counter.

PostgreSQL stores share a concurrency-safe connection pool.
MongoDB ClickStore uses a concurrency-safe collection handle.

Database calls propagate context cancellation.
Unique database indexes enforce code and email uniqueness even when
multiple goroutines or application processes perform concurrent inserts.