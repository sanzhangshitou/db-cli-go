package driver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	// 给 import 起别名 mysqlDriver，避免和本文件类型名 MySQL 混淆。
	mysqlDriver "github.com/go-sql-driver/mysql"

	"dbcli/internal/config"
)

// MySQL 实现 Driver 接口。
type MySQL struct {
	db *sql.DB
}

func (d *MySQL) Open(ctx context.Context, cfg config.Config) error {
	// mysqlDriver.NewConfig 生成 DSN 配置；
	// 用结构体而不是手拼字符串，可以正确处理密码里的特殊字符。
	mc := mysqlDriver.NewConfig()
	mc.User = cfg.User
	mc.Passwd = cfg.Password
	mc.Net = "tcp"
	// net.JoinHostPort 会自动处理 IPv6 的方括号与端口拼接。
	mc.Addr = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	mc.DBName = cfg.Database
	// time.Duration(cfg.Timeout) * time.Second 把“秒数”转成 Duration。
	mc.Timeout = time.Duration(cfg.Timeout) * time.Second
	mc.ReadTimeout = time.Duration(cfg.Timeout) * time.Second
	mc.WriteTimeout = time.Duration(cfg.Timeout) * time.Second
	mc.AllowNativePasswords = true

	// FormatDSN 把配置转成 "user:pass@tcp(host:port)/db" 形式。
	db, err := sql.Open("mysql", mc.FormatDSN())
	if err != nil {
		return New(CodeInternal, err.Error(), "")
	}

	// 后续任何步骤失败/panic，都通过 defer 关闭连接池。
	ready := false
	defer func() {
		if !ready {
			_ = db.Close()
		}
	}()

	// 单连接保证下面的会话级 SET 作用于执行查询的那条连接。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		return classifyMySQL(err, "open")
	}

	// 会话级加固：只读事务 + 服务端行数上限 + 服务端执行时间上限。
	// 默认只读；传 --allow-ops dml/ddl 后不再设置会话只读。
	// 某些 MySQL 分支可能不支持 MAX_EXECUTION_TIME，这里忽略错误（best-effort）。
	stmts := make([]string, 0, 3)
	if cfg.ReadOnly {
		stmts = append(stmts, "SET SESSION TRANSACTION READ ONLY")
	}
	stmts = append(stmts,
		fmt.Sprintf("SET SESSION sql_select_limit = %d", cfg.MaxRows+1),
		fmt.Sprintf("SET SESSION MAX_EXECUTION_TIME = %d", cfg.Timeout*1000),
	)
	for _, stmt := range stmts {
		// _, _ = 忽略返回的 sql.Result 和 error。
		_, _ = db.ExecContext(ctx, stmt)
	}

	d.db = db
	ready = true
	return nil
}

// Exec 的命名返回值用于 defer recover 修改。
func (d *MySQL) Exec(ctx context.Context, query string, maxRows int) (res *Result, err error) {
	// 先注册 panic 保护，最后执行；rows.Close 会先运行。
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

// classifyMySQL 根据 MySQL 错误码映射统一错误。
func classifyMySQL(err error, stage string) *CLIError {
	// errors.As 提取驱动特有的 *mysqlDriver.MySQLError。
	var me *mysqlDriver.MySQLError
	if errors.As(err, &me) {
		switch me.Number {
		case 1045, 1044, 1698, 1251: // 认证/权限错误
			return New(CodeAuthFailed, me.Error(), "检查 --user/--pwd 是否正确，以及账号是否允许从当前主机登录")
		case 1049: // 未知数据库
			return New(CodeInvalidArgs, me.Error(), "检查 --database 是否存在")
		case 1064, 1146, 1054, 1065: // 语法错误 / 表或列不存在
			return New(CodeQuerySyntax, me.Error(), "检查 --query 的 SQL 语法与表/列名")
		case 1142, 1227: // 权限不足
			return New(CodeQueryDenied, me.Error(), "当前账号没有执行该语句的权限")
		}
		return New(CodeInternal, me.Error(), "")
	}
	return classifyNet(err, stage)
}
