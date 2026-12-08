package driver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	// 给 SQLite 驱动包起别名 sqliteDriver，避免与当前文件的类型名冲突；
	// 下面 classifySQLite 会用到它的 *sqliteDriver.Error 类型。
	sqliteDriver "modernc.org/sqlite"

	"dbcli/internal/config"
)

// SQLite 实现 Driver 接口（Go 的接口是隐式实现：方法齐全即可）。
//
// db 使用标准库 *sql.DB。sql.Open 只是创建“连接池对象”，
// 真正建立连接发生在第一次 Ping/Query 时（惰性连接）。
type SQLite struct {
	db *sql.DB
}

func (d *SQLite) Open(ctx context.Context, cfg config.Config) error {
	path := strings.TrimSpace(cfg.Database)
	if path == "" {
		return New(CodeInvalidArgs, "--database is required for sqlite", "使用 --database 指定 SQLite 数据库文件路径")
	}

	// 只读模式（默认）不允许“打开不存在文件时自动创建空库”。
	// 传 --allow-ops dml/ddl 后 ReadOnly 为 false，允许创建。
	// os.Stat 返回 (FileInfo, error)；用 _ 忽略不需要的文件信息。
	if cfg.ReadOnly && !strings.HasPrefix(path, "file:") {
		if _, err := os.Stat(path); err != nil {
			return New(CodeInvalidArgs, fmt.Sprintf("sqlite database file %q is not accessible: %v", path, err), "检查 --database 路径；只读模式不会创建新文件")
		}
	}

	// "sqlite" 是驱动名，具体由 modernc.org/sqlite 的 init() 注册。
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return New(CodeInternal, err.Error(), "")
	}

	// 用 ready 标记是否成功接管连接池；defer 在函数返回时检查，
	// 失败/panic 就关闭，避免泄漏。
	ready := false
	defer func() {
		if !ready {
			_ = db.Close()
		}
	}()

	// 单连接：既避免 SQLite 写锁竞争，也让 PRAGMA 只作用于同一连接。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	// PingContext 真正建立连接，并尊重 ctx 的超时/取消。
	if err := db.PingContext(ctx); err != nil {
		return classifySQLite(err)
	}

	// 限制锁等待时间，避免数据库忙时无限阻塞。
	// `_, _ =` 表示忽略返回的 Result 和 error（这里是有意为之）。
	_, _ = db.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout = %d", cfg.Timeout*1000))
	if cfg.ReadOnly {
		// 第二道防线：即使 SQL 绕过白名单，SQLite 也拒绝写入。
		if _, err := db.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
			return classifySQLite(err)
		}
	}

	d.db = db
	ready = true
	return nil
}

// Exec 执行查询。
//
// 返回值写成命名形式 (res *Result, err error)，是为了在 defer recover 中
// 直接修改要返回的值。
func (d *SQLite) Exec(ctx context.Context, query string, maxRows int) (res *Result, err error) {
	// 驱动内部 panic 转结构化错误；先注册，所以最后执行。
	// 后面注册的 rows.Close() 会先运行。
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, panicError(r)
		}
	}()

	// QueryContext 支持超时/取消；它返回 *sql.Rows，必须 Close。
	rows, err := d.db.QueryContext(ctx, query)
	if err != nil {
		return nil, classifySQLite(err)
	}
	// defer 保证无论成功、报错还是 panic，结果集都会被关闭。
	defer rows.Close()

	return scanRows(rows, maxRows)
}

func (d *SQLite) Close() error {
	if d.db != nil {
		return d.db.Close()
	}
	return nil
}

// classifySQLite 把 modernc sqlite 的错误映射成统一错误码。
func classifySQLite(err error) *CLIError {
	// errors.Is 判断错误链中是否包含 context 超时/取消。
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return New(CodeQueryTimeout, err.Error(), "增大 --timeout 或优化查询")
	}

	// errors.As 把错误链中的 *sqliteDriver.Error 提取出来。
	var se *sqliteDriver.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case 1: // SQLITE_ERROR：语法错误、表/列不存在
			return New(CodeQuerySyntax, se.Error(), "检查 --query 的 SQL 语法与表/列名")
		case 5, 6: // SQLITE_BUSY / SQLITE_LOCKED
			return New(CodeQueryTimeout, se.Error(), "数据库被其他连接占用，稍后重试或增大 --timeout")
		case 8: // SQLITE_READONLY
			return New(CodeQueryDenied, se.Error(), "数据库处于只读状态；确需写入请传 --allow-ops dml 或 ddl")
		case 14, 26: // SQLITE_CANTOPEN / SQLITE_NOTADB
			return New(CodeInvalidArgs, se.Error(), "检查 --database 是否为有效的 SQLite 文件路径")
		}
		return New(CodeInternal, se.Error(), "")
	}
	return classifyNet(err, "")
}
