# Short Link Service Implementation Plan

> Historical plan note: this plan describes the original single-domain delivery. The repository now includes a verified multi-domain and encrypted-promotion extension documented in `README.md` and the “多域名推广扩展” section of the design specification. Those current-state documents supersede single-domain examples in this historical execution plan.

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a self-hosted Go service that turns an authenticated long URL submission into a durable short URL and reliably redirects public visitors.

**Architecture:** A single Go HTTP process owns validation, cryptographic short-code generation, SQLite persistence, the admin UI, redirect handling, health checks, and a backup subcommand. Docker Compose runs the app behind Caddy, which terminates HTTPS and persists ACME state.

**Tech Stack:** Go 1.26.5, standard `net/http`, `modernc.org/sqlite`, SQLite WAL, HTML/CSS/vanilla JavaScript, Docker Compose, Caddy 2.

## Global Constraints

- Only `http` and `https` target URLs are accepted; they require a hostname, contain no userinfo, and are at most 8192 UTF-8 bytes after trimming.
- Short codes are seven characters from `0-9a-zA-Z`, generated with `crypto/rand`, with database uniqueness as the final collision check and ten attempts maximum.
- Duplicate target URLs return the existing link and do not create another mapping.
- Public redirects use `302 Found` plus `Cache-Control: no-store`.
- `ADMIN_TOKEN` is required and contains at least 32 characters; secrets never enter URLs or logs.
- SQLite uses WAL, `synchronous=FULL`, `busy_timeout=5000`, and a local persistent filesystem.
- The redirect path never records click statistics or performs a network request to the target.
- Production traffic enters through Caddy on ports 80/443; the Go service is not published directly by Compose.
- Every behavior is test-first, and final completion requires tests, static checks, binary build, Docker build, Compose validation, persistence, backup, and HTTP end-to-end evidence.

---

### Task 1: Bootstrap configuration and URL/short-code rules

**Files:**
- Create: `.gitignore`
- Create: `go.mod`
- Create: `internal/config/config.go`
- Create: `internal/config/config_test.go`
- Create: `internal/link/rules.go`
- Create: `internal/link/rules_test.go`

**Interfaces:**
- Produces: `config.Load() (config.Config, error)` and `config.Config{ListenAddr, BaseURL, DatabasePath, AdminToken, TrustProxyHeaders}`.
- Produces: `link.ValidateTarget(string) (string, error)` and `link.GenerateCode(io.Reader) (string, error)`.

- [ ] **Step 1: Write failing configuration and rule tests**

```go
func TestLoadRejectsShortToken(t *testing.T) {
    t.Setenv("ADMIN_TOKEN", "short")
    if _, err := Load(); err == nil { t.Fatal("expected error") }
}

func TestValidateTarget(t *testing.T) {
    got, err := ValidateTarget("  https://example.com/a?q=1  ")
    if err != nil || got != "https://example.com/a?q=1" { t.Fatalf("got %q, %v", got, err) }
}

func TestGenerateCode(t *testing.T) {
    code, err := GenerateCode(rand.Reader)
    if err != nil || !regexp.MustCompile(`^[0-9A-Za-z]{7}$`).MatchString(code) { t.Fatalf("%q %v", code, err) }
}
```

- [ ] **Step 2: Run the focused tests and confirm they fail**

Run: `go test ./internal/config ./internal/link`

Expected: FAIL because the packages and functions do not exist.

- [ ] **Step 3: Implement minimal configuration and rules**

`Load` reads defaults `:8080`, `http://localhost:8080`, and `./data/shortlink.db`; parses `TRUST_PROXY_HEADERS` with `strconv.ParseBool`; validates `BASE_URL` as absolute HTTP(S); and rejects an `ADMIN_TOKEN` shorter than 32 characters. `ValidateTarget` trims, enforces the global URL rules, and returns the exact trimmed URL. `GenerateCode` uses rejection sampling over Base62 so byte modulo bias is not introduced.

```go
const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
const codeLength = 7

func GenerateCode(r io.Reader) (string, error) {
    out := make([]byte, codeLength)
    one := []byte{0}
    for i := range out {
        for {
            if _, err := io.ReadFull(r, one); err != nil { return "", err }
            if int(one[0]) >= 256-(256%len(alphabet)) { continue }
            out[i] = alphabet[int(one[0])%len(alphabet)]
            break
        }
    }
    return string(out), nil
}
```

- [ ] **Step 4: Run and pass focused tests**

Run: `go test ./internal/config ./internal/link`

Expected: PASS.

- [ ] **Step 5: Commit Task 1**

```bash
git add .gitignore go.mod internal/config internal/link
git commit -m "feat: add short link configuration and rules"
```

### Task 2: Add durable SQLite link storage

**Files:**
- Create: `internal/store/sqlite.go`
- Create: `internal/store/sqlite_test.go`

**Interfaces:**
- Consumes: `link.GenerateCode(io.Reader) (string, error)`.
- Produces: `store.Link{Code, TargetURL string; CreatedAt time.Time}`.
- Produces: `store.SQLite.Open(path string) (*SQLite, error)`, `CreateOrGet(ctx context.Context, target string, random io.Reader) (Link, bool, error)`, `GetByCode(ctx context.Context, code string) (Link, error)`, `Ping(ctx context.Context) error`, and `Close() error`.
- Produces: sentinel `store.ErrNotFound`.

- [ ] **Step 1: Write failing storage tests**

Tests create a temporary database and assert: first creation returns `created=true`; repeated target returns `created=false` with the same code; lookup returns the target; unknown code returns `ErrNotFound`; a deterministic reader producing a colliding first code retries and stores a second code; closing and reopening preserves data.

```go
first, created, err := db.CreateOrGet(ctx, "https://example.com/a", bytes.NewReader(bytes.Repeat([]byte{1}, 64)))
if err != nil || !created { t.Fatalf("%+v %v", first, err) }
again, created, err := db.CreateOrGet(ctx, "https://example.com/a", rand.Reader)
if err != nil || created || again.Code != first.Code { t.Fatalf("%+v %v", again, err) }
```

- [ ] **Step 2: Run the storage test and confirm failure**

Run: `go test ./internal/store -run TestSQLite -v`

Expected: FAIL because `SQLite` is undefined.

- [ ] **Step 3: Implement schema, pragmas, create/get, and collision retry**

Open a DSN with `_pragma=journal_mode(WAL)`, `_pragma=synchronous(FULL)`, `_pragma=busy_timeout(5000)`, and `_pragma=foreign_keys(ON)`. Create the `links` table, use `INSERT ... ON CONFLICT(target_url) DO NOTHING`, query by target after target conflict, retry code uniqueness conflicts up to ten times, and store timestamps as RFC3339Nano UTC strings. Wrap database errors without exposing them through HTTP.

- [ ] **Step 4: Run storage and full tests**

Run: `go test ./internal/store -v && go test ./...`

Expected: PASS.

- [ ] **Step 5: Commit Task 2**

```bash
git add go.mod go.sum internal/store
git commit -m "feat: persist short links in sqlite"
```

### Task 3: Implement authenticated API, admin UI, redirects, and health

**Files:**
- Create: `internal/httpapi/server.go`
- Create: `internal/httpapi/server_test.go`
- Create: `internal/httpapi/admin.html`

**Interfaces:**
- Consumes: `store.CreateOrGet`, `store.GetByCode`, `store.Ping`, `link.ValidateTarget`, and `config.Config`.
- Produces: `httpapi.New(config.Config, *store.SQLite, io.Reader, *slog.Logger) http.Handler`.

- [ ] **Step 1: Write failing handler tests**

Use `httptest.NewServer` with a temporary database. Cover unauthorized creation, malformed/oversized/invalid input, 201 first creation, 200 duplicate creation, JSON response fields, 302 redirect, `Location`, `Cache-Control: no-store`, 404 unknown code, `/admin`, `/healthz`, `/readyz`, and method-not-allowed responses.

```go
req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/links", strings.NewReader(`{"url":"https://example.com/a"}`))
req.Header.Set("Authorization", "Bearer "+token)
req.Header.Set("Content-Type", "application/json")
resp, err := http.DefaultClient.Do(req)
if err != nil || resp.StatusCode != http.StatusCreated { t.Fatalf("%v %v", resp, err) }
```

Use a client with `CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }` for redirect assertions.

- [ ] **Step 2: Run focused tests and confirm failure**

Run: `go test ./internal/httpapi -v`

Expected: FAIL because the HTTP package is absent.

- [ ] **Step 3: Implement routing and response behavior**

Use `http.ServeMux` with exact routes for `/admin`, `/api/v1/links`, `/healthz`, and `/readyz`, plus a final `/` redirect handler. Protect only the create API. Compare SHA-256 digests of supplied and configured tokens with `subtle.ConstantTimeCompare`. Apply `http.MaxBytesReader` at 16 KiB, reject trailing JSON values, produce a consistent `{"error":"..."}` JSON shape, and never log authorization values. Embed `admin.html` with `go:embed`; its JavaScript sends the Token only in the Authorization header and keeps it in `sessionStorage`.

- [ ] **Step 4: Run handler and full tests**

Run: `go test ./internal/httpapi -v && go test ./...`

Expected: PASS.

- [ ] **Step 5: Commit Task 3**

```bash
git add internal/httpapi
git commit -m "feat: add short link HTTP service"
```

### Task 4: Add process lifecycle and consistent backup

**Files:**
- Create: `internal/backup/backup.go`
- Create: `internal/backup/backup_test.go`
- Create: `cmd/shortlink/main.go`
- Create: `cmd/shortlink/main_test.go`

**Interfaces:**
- Consumes: `config.Load`, `store.Open`, and `httpapi.New`.
- Produces: command `shortlink serve` (also the default with no subcommand).
- Produces: command `shortlink backup --database <path> --output <path>`.
- Produces: `backup.Create(ctx context.Context, databasePath, outputPath string) error` using SQLite `VACUUM INTO`.

- [ ] **Step 1: Write failing backup and command parsing tests**

Create a source database with one link, call `backup.Create`, open the output database, and assert the link exists. Test that the command parser selects default serve mode, accepts explicit serve mode, requires backup output, and rejects unknown commands.

- [ ] **Step 2: Run focused tests and confirm failure**

Run: `go test ./internal/backup ./cmd/shortlink -v`

Expected: FAIL because backup and command functions are absent.

- [ ] **Step 3: Implement backup and server lifecycle**

Escape the destination path as a SQLite string literal, reject an existing output, create its parent directory, run `VACUUM INTO`, and remove incomplete output on failure. The server uses explicit `ReadHeaderTimeout: 5s`, `ReadTimeout: 10s`, `WriteTimeout: 10s`, `IdleTimeout: 60s`; logs JSON through `slog`; listens for `SIGINT`/`SIGTERM`; calls `Shutdown` with a 10-second context; and closes SQLite after requests drain.

- [ ] **Step 4: Run tests, vet, and build**

Run: `go test ./... && go vet ./... && go build -o ./bin/shortlink ./cmd/shortlink`

Expected: all commands exit 0 and `./bin/shortlink` exists.

- [ ] **Step 5: Commit Task 4**

```bash
git add cmd internal/backup go.mod go.sum
git commit -m "feat: add lifecycle and sqlite backup"
```

### Task 5: Package production deployment and operations documentation

**Files:**
- Create: `.dockerignore`
- Create: `.env.example`
- Create: `Dockerfile`
- Create: `compose.yaml`
- Create: `Caddyfile`
- Create: `README.md`
- Create: `scripts/smoke.sh`

**Interfaces:**
- Consumes: the `shortlink` binary, `/readyz`, and environment variables defined by `config.Config`.
- Produces: `docker compose up -d --build`, local smoke verification, backup and restore commands, domain/DNS/firewall instructions, and a documented scaling boundary.

- [ ] **Step 1: Add packaging files with production-safe defaults**

The Dockerfile uses a pinned Go builder and Alpine runtime, runs as a non-root user, exposes 8080, and defines a wget health check. Compose mounts `shortlink_data`, `caddy_data`, and `caddy_config`; publishes only Caddy 80/443; sets `restart: unless-stopped`; waits for app health; and loads `.env`. Caddy uses `{$SHORT_DOMAIN}` and `reverse_proxy app:8080` with `/readyz` active health checks.

- [ ] **Step 2: Add exact usage and operations documentation**

README covers local prerequisites, secure token generation (`openssl rand -hex 32`), local run, API curl, Docker deployment, DNS A/AAAA rules, ports 80/443, Caddy certificate persistence, backup to a host-mounted directory, restore steps, upgrade/rollback, logs, health endpoints, common failures, mainland China ICP/line-quality considerations, and the single-node availability boundary.

- [ ] **Step 3: Add an executable end-to-end smoke script**

`scripts/smoke.sh` accepts `BASE_URL`, `ADMIN_TOKEN`, and `TARGET_URL`; posts JSON with `curl`; extracts `short_url` without jq by using a small POSIX `sed` expression; requests it without following redirects; and asserts status 302 plus exact Location.

- [ ] **Step 4: Validate packaging locally**

Run:

```bash
docker build -t shortlink:local .
SHORT_DOMAIN=localhost ADMIN_TOKEN=0123456789abcdef0123456789abcdef BASE_URL=http://localhost:8080 docker compose config
```

Expected: image build succeeds and Compose renders without missing variables or syntax errors.

- [ ] **Step 5: Commit Task 5**

```bash
git add .dockerignore .env.example Dockerfile compose.yaml Caddyfile README.md scripts
git commit -m "docs: add production deployment and operations"
```

### Task 6: Complete runtime, persistence, backup, and audit verification

**Files:**
- Modify only files whose behavior fails verification.
- Update: `README.md` if an actual command differs from documented behavior.

**Interfaces:**
- Consumes all previous deliverables.
- Produces reproducible test/build/runtime evidence and a clean worktree except generated `.omx` and `.codebase-memory` state ignored by Git.

- [ ] **Step 1: Run formatting and static/full test gates**

Run:

```bash
gofmt -w cmd internal
go test -race ./...
go vet ./...
go build -trimpath -o ./bin/shortlink ./cmd/shortlink
```

Expected: every command exits 0.

- [ ] **Step 2: Verify direct runtime, idempotence, redirect, and restart persistence**

Start the binary with a temporary database and fixed token; wait for `/readyz`; create a link twice; assert first status 201, second status 200, identical code, redirect status 302, exact Location, and `Cache-Control: no-store`; stop and restart with the same database; assert the short code still redirects correctly.

- [ ] **Step 3: Verify consistent backup and restore readability**

Run the backup command against the populated database, start a second process using the backup file, and assert the existing short code redirects to the original target.

- [ ] **Step 4: Verify Docker and Compose gates**

Run `docker build -t shortlink:verify .`, `docker run` against a temporary volume and confirm `/readyz`, then run `docker compose config`. If the Docker daemon is unavailable, report that gate separately rather than claiming it passed.

- [ ] **Step 5: Run completion audit and final commit**

Map every requirement in `docs/superpowers/specs/2026-07-14-short-link-service-design.md` to a file and command result, check `git diff --check`, inspect `git status --short`, and commit only verification-driven corrections:

```bash
git add -A
git commit -m "test: verify short link service end to end"
```
