package driver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"

	"dbcli/internal/config"
)

// Postgres implements Driver for PostgreSQL.
type Postgres struct {
	db *sql.DB
}

func (d *Postgres) Open(ctx context.Context, cfg config.Config) error {
	u := url.URL{
		Scheme: "postgres",
		Host:   net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
	}
	if cfg.User != "" || cfg.Password != "" {
		u.User = url.UserPassword(cfg.User, cfg.Password)
	}
	if cfg.Database != "" {
		u.Path = "/" + cfg.Database
	}
	q := url.Values{}
	q.Set("sslmode", "prefer")
	q.Set("connect_timeout", strconv.Itoa(cfg.Timeout))
	q.Set("application_name", "dbcli")
	u.RawQuery = q.Encode()

	db, err := sql.Open("pgx", u.String())
	if err != nil {
		return New(CodeInternal, err.Error(), "")
	}
	// Close the pool if any step below fails or panics.
	ready := false
	defer func() {
		if !ready {
			_ = db.Close()
		}
	}()

	// Single connection keeps the session-level hardening below effective.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		return classifyPostgres(err, "open")
	}

	// Best-effort server-side hardening: read-only transactions and a
	// server-side statement timeout.
	_, _ = db.ExecContext(ctx, "SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY")
	_, _ = db.ExecContext(ctx, fmt.Sprintf("SET statement_timeout = %d", cfg.Timeout*1000))

	d.db = db
	ready = true
	return nil
}

func (d *Postgres) Exec(ctx context.Context, query string, maxRows int) (res *Result, err error) {
	// Convert driver panics into structured errors; the deferred rows.Close
	// below still runs before this handler.
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, panicError(r)
		}
	}()

	rows, err := d.db.QueryContext(ctx, query)
	if err != nil {
		return nil, classifyPostgres(err, "exec")
	}
	defer rows.Close()
	return scanRows(rows, maxRows)
}

func (d *Postgres) Close() error {
	if d.db != nil {
		return d.db.Close()
	}
	return nil
}

func classifyPostgres(err error, stage string) *CLIError {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "28P01", "28000":
			return New(CodeAuthFailed, pgErr.Error(), "检查 --user/--pwd 是否正确")
		case "3D000":
			return New(CodeInvalidArgs, pgErr.Error(), "检查 --database 是否存在")
		case "42601", "42P01", "42703", "42883", "22P02":
			return New(CodeQuerySyntax, pgErr.Error(), "检查 --query 的 SQL 语法与表/列名")
		case "42501":
			return New(CodeQueryDenied, pgErr.Error(), "当前账号没有执行该语句的权限")
		}
		return New(CodeInternal, pgErr.Error(), "")
	}
	return classifyNet(err, stage)
}
