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
	// 下划线 import：只注册 database/sql 驱动 "pgx"，不直接使用包内符号。
	_ "github.com/jackc/pgx/v5/stdlib"

	"dbcli/internal/config"
)

// Postgres 实现 Driver 接口。
type Postgres struct {
	db *sql.DB
}

func (d *Postgres) Open(ctx context.Context, cfg config.Config) error {
	// 用 net/url 构造连接串，而不是手拼字符串：
	// 用户名/密码里的特殊字符会自动转义。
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

	// url.Values 本质是 map[string][]string，Encode() 生成 query string。
	q := url.Values{}
	q.Set("sslmode", "prefer")
	q.Set("connect_timeout", strconv.Itoa(cfg.Timeout))
	q.Set("application_name", "dbcli")
	u.RawQuery = q.Encode()

	db, err := sql.Open("pgx", u.String())
	if err != nil {
		return New(CodeInternal, err.Error(), "")
	}

	// 失败时关闭连接池。
	ready := false
	defer func() {
		if !ready {
			_ = db.Close()
		}
	}()

	// 单连接保证会话级 SET 对后续查询生效。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		return classifyPostgres(err, "open")
	}

	// 会话级只读 + 语句超时（best-effort）。
	// 默认只读；传 --allow-ops dml/ddl 后不再设置会话只读。
	if cfg.ReadOnly {
		_, _ = db.ExecContext(ctx, "SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY")
	}
	_, _ = db.ExecContext(ctx, fmt.Sprintf("SET statement_timeout = %d", cfg.Timeout*1000))

	d.db = db
	ready = true
	return nil
}

// Exec 的命名返回值用于 defer recover 修改。
func (d *Postgres) Exec(ctx context.Context, query string, maxRows int) (res *Result, err error) {
	// panic 保护；rows.Close 会先于它执行。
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

// classifyPostgres 根据 SQLSTATE 错误码映射统一错误。
func classifyPostgres(err error, stage string) *CLIError {
	// pgx 的服务器错误类型是 *pgconn.PgError，Code 字段是 SQLSTATE。
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "28P01", "28000": // 密码错误 / 认证失败
			return New(CodeAuthFailed, pgErr.Error(), "检查 --user/--pwd 是否正确")
		case "3D000": // 数据库不存在
			return New(CodeInvalidArgs, pgErr.Error(), "检查 --database 是否存在")
		case "42601", "42P01", "42703", "42883", "22P02": // 语法 / 表列 / 参数类型错误
			return New(CodeQuerySyntax, pgErr.Error(), "检查 --query 的 SQL 语法与表/列名")
		case "42501": // 权限不足
			return New(CodeQueryDenied, pgErr.Error(), "当前账号没有执行该语句的权限")
		}
		return New(CodeInternal, pgErr.Error(), "")
	}
	return classifyNet(err, stage)
}
