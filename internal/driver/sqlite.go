package driver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	sqliteDriver "modernc.org/sqlite"

	"dbcli/internal/config"
)

// SQLite implements Driver for SQLite files.
type SQLite struct {
	db *sql.DB
}

func (d *SQLite) Open(ctx context.Context, cfg config.Config) error {
	path := strings.TrimSpace(cfg.Database)
	if path == "" {
		return New(CodeInvalidArgs, "--database is required for sqlite", "使用 --database 指定 SQLite 数据库文件路径")
	}
	// Read-only mode must not silently create an empty database file.
	if cfg.ReadOnly && !strings.HasPrefix(path, "file:") {
		if _, err := os.Stat(path); err != nil {
			return New(CodeInvalidArgs, fmt.Sprintf("sqlite database file %q is not accessible: %v", path, err), "检查 --database 路径；只读模式不会创建新文件")
		}
	}

	db, err := sql.Open("sqlite", path)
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

	// SQLite writes are serialized; a single connection also keeps the
	// read-only PRAGMA effective for every query.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		return classifySQLite(err)
	}
	// Bound lock waits so a busy database cannot hang the CLI.
	_, _ = db.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout = %d", cfg.Timeout*1000))
	if cfg.ReadOnly {
		if _, err := db.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
			return classifySQLite(err)
		}
	}
	d.db = db
	ready = true
	return nil
}

func (d *SQLite) Exec(ctx context.Context, query string, maxRows int) (res *Result, err error) {
	// Convert driver panics into structured errors; the deferred rows.Close
	// below still runs before this handler.
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, panicError(r)
		}
	}()

	rows, err := d.db.QueryContext(ctx, query)
	if err != nil {
		return nil, classifySQLite(err)
	}
	defer rows.Close()
	return scanRows(rows, maxRows)
}

func (d *SQLite) Close() error {
	if d.db != nil {
		return d.db.Close()
	}
	return nil
}

func classifySQLite(err error) *CLIError {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return New(CodeQueryTimeout, err.Error(), "增大 --timeout 或优化查询")
	}

	var se *sqliteDriver.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case 1: // SQLITE_ERROR (syntax error, no such table/column)
			return New(CodeQuerySyntax, se.Error(), "检查 --query 的 SQL 语法与表/列名")
		case 5, 6: // SQLITE_BUSY, SQLITE_LOCKED
			return New(CodeQueryTimeout, se.Error(), "数据库被其他连接占用，稍后重试或增大 --timeout")
		case 8: // SQLITE_READONLY
			return New(CodeQueryDenied, se.Error(), "数据库处于只读状态，去掉 --read-only 才能写入")
		case 14, 26: // SQLITE_CANTOPEN, SQLITE_NOTADB
			return New(CodeInvalidArgs, se.Error(), "检查 --database 是否为有效的 SQLite 文件路径")
		}
		return New(CodeInternal, se.Error(), "")
	}
	return classifyNet(err, "")
}
