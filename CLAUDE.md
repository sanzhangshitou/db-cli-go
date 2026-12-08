# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`dbcli` is a single-binary Go CLI (module `dbcli`, Go 1.27.4) that lets AI agents query MySQL, PostgreSQL, Redis, and SQLite through one parameter set and a stable JSON contract. It is not an MCP server: every invocation is a short-lived process; there is no interactive shell, connection pooling, or streaming.

Two behaviors define the project:

- **SQL is read-only by default.** Only DQL runs unless `--allow-ops` explicitly enables other operation classes.
- **Redis is not classified.** All non-empty Redis commands are allowed; `--allow-ops` is ignored for Redis.

## Commands

```bash
go build -o dbcli .                 # build (on Windows: dbcli.exe)
go test ./... -count=1              # full test suite
go test ./internal/guard -run TestCheckSQLWithAllowOps -v   # single test
go vet ./...
gofmt -l .                          # make lint uses this

make build   # trimpath + -s -w
make test
make vet
make lint    # fails if gofmt reports files
make dist    # cross-compile into dist/
```

No external database is needed for `go test ./...`; SQLite tests use `t.TempDir()` and the Redis/driver tests cover pure helpers.

## Request flow

`main.go` only calls `cmd.Run(os.Args[1:], stdin, stdout, stderr)` and exits with its return code.

`cmd/root.go` `Run`:

1. Parse flags. Port defaults are **not** flag defaults: `config.Normalize` fills them after `--type` is known.
2. `--help` / `--schema` short-circuit before required-argument validation.
3. Resolve password: `--pwd` > `DBCLI_PWD` > `--pwd-file` > `--pwd -` (stdin).
4. `config.Normalize` produces `*config.Config` (type aliases, port/user defaults, `--allow-ops` parsing, `ReadOnly`).
5. `guard.CheckWithOps(cfg.Type, cfg.Query, cfg.AllowOps)` runs **before connecting**.
6. `driver.NewForType` → `Open` (Ping + session hardening) → `Exec` → `output.Success` / `output.Error`.
7. Exit codes: `0` success (including truncation/help/schema), `1` business error, `2` `INVALID_ARGS`.

## Two-layer read-only model (critical)

Layer 1 — `internal/guard/readonly.go`:

- First-keyword classification into `dql/dml/ddl/dcl/tcl/utility`; `all` expands to everything and permits unrecognized statements.
- Default only DQL passes; disallowed SQL is rejected before any connection and returned as `QUERY_DENIED` with `error.manual_sql`.
- `WITH`/`EXPLAIN` bodies are scanned for write keywords (EXPLAIN option words like `ANALYZE`/`BUFFERS` are skipped first). Multi-statement SQL and `SELECT ... INTO OUTFILE/DUMPFILE` are always rejected; locking reads require `dml`.
- Redis only checks that the command is non-empty.

Layer 2 — drivers:

- When `cfg.ReadOnly` is true: MySQL `SET SESSION TRANSACTION READ ONLY`, PostgreSQL `SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY`, SQLite `PRAGMA query_only = ON`.
- `config.Normalize` sets `ReadOnly=false` if any non-`dql` SQL class is allowed; it is always false for Redis.
- SQLite also refuses to auto-create a missing file in read-only mode.
- The `--read-only` flag is accepted for compatibility but has no effect; write access is controlled solely by `--allow-ops`.

When adding or recategorizing a statement, keep these in sync: `sqlCategory` in `internal/guard/readonly.go`, the valid set in `config.NormalizeAllowOps`, the `ReadOnly` computation in `config.Normalize`, `--allow-ops` docs in `cmd/help.go`, README, and tests. The guard is best-effort keyword matching; do not remove the session-level layer.

## Output and contract

- JSON shapes live in `internal/output/json.go`; the error envelope and codes live in `internal/driver/driver.go`.
- `columns`/`rows` are normalized to `[]` (never `null`). Redis uses a different shape (`result`), and `HGETALL` becomes an object.
- `cmd/help.go` builds `--help` and `--schema`; `argDocs()` is shared by both. `--help` emits text on a TTY and JSON when piped (overridable with `--format json|text`). Version lives in that file.
- Field names, error codes, `manual_sql`, and exit codes are the public API: change them only with matching help/schema/README/test updates.

## Driver notes

- MySQL/PostgreSQL/SQLite share `database/sql`, `scanRows`, `convertValue`, and `classifyNet`. Each driver maps vendor errors to CLI error codes.
- All SQL drivers set `SetMaxOpenConns(1)` / `SetMaxIdleConns(1)` so session `SET`/`PRAGMA` applies to the query connection.
- `Exec` uses `QueryContext` for every statement, including DML/DDL (DDL returns empty `columns`).
- Truncation: `scanRows` stops at `maxRows` and sets `truncated`; MySQL additionally sets `sql_select_limit = maxRows+1`.
- Redis uses go-redis RESP2; arrays are capped by `--max-rows` before JSON conversion.

## Testing conventions

- `cmd/root_test.go` drives `cmd.Run` with `bytes.Buffer`; SQLite fixtures are seeded by opening `driver.SQLite` directly with `ReadOnly=false`, because the CLI path is read-only by default.
- Guard tests are table-driven and assert both allowed and denied queries per class.
- Avoid adding tests that require a live MySQL/PostgreSQL/Redis instance to the default `go test ./...` run.

## Style

- Comments and user-facing messages are in Chinese; use standard Go doc comments.
- Keep `--help` text, JSON help/schema, README, and actual behavior consistent.
- Binaries, `dist/`, `*.db`, and coverage artifacts are gitignored.
