package driver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"

	"dbcli/internal/config"
)

// MySQL implements Driver for MySQL.
type MySQL struct {
	db *sql.DB
}

func (d *MySQL) Open(ctx context.Context, cfg config.Config) error {
	mc := mysqlDriver.NewConfig()
	mc.User = cfg.User
	mc.Passwd = cfg.Password
	mc.Net = "tcp"
	mc.Addr = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	mc.DBName = cfg.Database
	mc.Timeout = time.Duration(cfg.Timeout) * time.Second
	mc.ReadTimeout = time.Duration(cfg.Timeout) * time.Second
	mc.WriteTimeout = time.Duration(cfg.Timeout) * time.Second
	mc.AllowNativePasswords = true

	db, err := sql.Open("mysql", mc.FormatDSN())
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
		return classifyMySQL(err, "open")
	}

	// Best-effort server-side hardening: read-only transactions, a hard row
	// cap and a server-side execution time cap. Unsupported variables are
	// ignored (e.g. MariaDB's max_execution_time); the query whitelist remains
	// the primary guard.
	for _, stmt := range []string{
		"SET SESSION TRANSACTION READ ONLY",
		fmt.Sprintf("SET SESSION sql_select_limit = %d", cfg.MaxRows+1),
		fmt.Sprintf("SET SESSION MAX_EXECUTION_TIME = %d", cfg.Timeout*1000),
	} {
		_, _ = db.ExecContext(ctx, stmt)
	}

	d.db = db
	ready = true
	return nil
}

func (d *MySQL) Exec(ctx context.Context, query string, maxRows int) (res *Result, err error) {
	// Convert driver panics into structured errors; the deferred rows.Close
	// below still runs before this handler.
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, panicError(r)
		}
	}()

	rows, err := d.db.QueryContext(ctx, query)
	if err != nil {
		return nil, classifyMySQL(err, "exec")
	}
	defer rows.Close()
	return scanRows(rows, maxRows)
}

func (d *MySQL) Close() error {
	if d.db != nil {
		return d.db.Close()
	}
	return nil
}

func classifyMySQL(err error, stage string) *CLIError {
	var me *mysqlDriver.MySQLError
	if errors.As(err, &me) {
		switch me.Number {
		case 1045, 1044, 1698, 1251:
			return New(CodeAuthFailed, me.Error(), "检查 --user/--pwd 是否正确，以及账号是否允许从当前主机登录")
		case 1049:
			return New(CodeInvalidArgs, me.Error(), "检查 --database 是否存在")
		case 1064, 1146, 1054, 1065:
			return New(CodeQuerySyntax, me.Error(), "检查 --query 的 SQL 语法与表/列名")
		case 1142, 1227:
			return New(CodeQueryDenied, me.Error(), "当前账号没有执行该语句的权限")
		}
		return New(CodeInternal, me.Error(), "")
	}
	return classifyNet(err, stage)
}
