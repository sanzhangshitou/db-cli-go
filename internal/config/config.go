// Package config 负责把命令行原始参数规范化成驱动可用的 Config。
//
// Go 的约定：包名小写、简短；导出的标识符（首字母大写）可以被其他包访问，
// 未导出的（首字母小写）只在当前包内可见。
package config

import (
	"fmt"
	"strings"
)

// 常量块：const (...) 可以一次声明多个常量。
// 这些常量在其他包中可以这样使用：config.DefaultMaxRows。
const (
	DefaultMaxRows = 1000
	MaxRowsLimit   = 10000
	DefaultTimeout = 30
	TimeoutLimit   = 300
)

// Config 是规范化后的配置，字段都是值类型（string/int/bool），
// 可以安全地在各层之间按值传递或取地址。
type Config struct {
	Type     string
	Host     string
	Port     int
	User     string
	Password string
	Database string
	DB       int
	Query    string
	Format   string
	MaxRows  int
	Timeout  int
	ReadOnly bool
}

// Options 是命令行原始输入。
//
// 带 *Set 后缀的 bool 字段用来记录“用户是否显式传了这个参数”，
// 因为只看值无法区分“没传”和“传了默认值”。
// 例如 --port 依赖 --type 决定默认值，所以必须知道用户到底传没传端口。
//
// Go 没有“可选参数”语法，通常用这种“原始参数结构体 + 规范化函数”模式。
type Options struct {
	Type     string
	Host     string
	Port     int
	PortSet  bool
	User     string
	Password string
	Database string
	DB       int
	Query    string
	QuerySet bool
	SQL      string
	SQLSet   bool
	Format   string
	MaxRows  int
	Timeout  int
}

// Normalize 校验参数、应用按类型区分的默认值，返回规范化后的 Config。
//
// Go 的错误处理约定：把 error 作为最后一个返回值；调用方用
// `cfg, err := Normalize(...)` 接收，然后 `if err != nil { ... }`。
// 参数 o 按值传递，函数内部修改 o 不会影响调用方。
func Normalize(o Options) (*Config, error) {
	// strings 包提供常见的字符串操作；TrimSpace 去掉首尾空白。
	typ := strings.ToLower(strings.TrimSpace(o.Type))

	// Go 的 switch 默认不会“贯穿”到下一个 case，因此不需要 break。
	// 多个值可以写在同一个 case 里，用逗号分隔。
	switch typ {
	case "mysql", "pgsql", "redis", "sqlite":
		// 合法类型，什么都不做。
	case "postgres", "postgresql":
		typ = "pgsql"
	case "":
		return nil, fmt.Errorf("--type is required (mysql, pgsql, redis or sqlite)")
	default:
		// %q 会输出带引号的字符串，%s 则不带引号。
		return nil, fmt.Errorf("unsupported --type %q (want mysql, pgsql, redis or sqlite)", o.Type)
	}

	host := strings.TrimSpace(o.Host)
	if typ != "sqlite" && host == "" {
		return nil, fmt.Errorf("--host is required")
	}
	if typ == "sqlite" && strings.TrimSpace(o.Database) == "" {
		return nil, fmt.Errorf("--database is required for sqlite (path to the database file)")
	}

	// 两个别名同时出现是非法参数。
	if o.QuerySet && o.SQLSet {
		return nil, fmt.Errorf("--sql and --query are mutually exclusive")
	}
	query := o.Query
	if o.SQLSet {
		query = o.SQL
	}
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("--query (or --sql) is required")
	}

	port := o.Port
	if typ == "sqlite" {
		// SQLite 是文件数据库，host/port/user/pwd 都无意义。
		port = 0
	} else {
		if !o.PortSet {
			// 用户没传端口时才回填默认值。
			switch typ {
			case "mysql":
				port = 3306
			case "pgsql":
				port = 5432
			case "redis":
				port = 6379
			}
		}
		if port < 1 || port > 65535 {
			return nil, fmt.Errorf("--port must be between 1 and 65535, got %d", port)
		}
	}

	user := o.User
	if typ == "redis" && user == "" {
		user = "default"
	}

	if o.DB < 0 {
		return nil, fmt.Errorf("--db must be non-negative, got %d", o.DB)
	}

	format := strings.ToLower(strings.TrimSpace(o.Format))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "table" {
		return nil, fmt.Errorf("unsupported --format %q (want json or table)", o.Format)
	}

	if o.MaxRows < 1 || o.MaxRows > MaxRowsLimit {
		return nil, fmt.Errorf("--max-rows must be between 1 and %d, got %d", MaxRowsLimit, o.MaxRows)
	}
	if o.Timeout < 1 || o.Timeout > TimeoutLimit {
		return nil, fmt.Errorf("--timeout must be between 1 and %d seconds, got %d", TimeoutLimit, o.Timeout)
	}

	// 返回结构体指针 &Config{...}。
	// 调用方拿到 *Config 后可以传给驱动，避免复制整个结构体。
	return &Config{
		Type:     typ,
		Host:     host,
		Port:     port,
		User:     user,
		Password: o.Password,
		Database: o.Database,
		DB:       o.DB,
		Query:    query,
		Format:   format,
		MaxRows:  o.MaxRows,
		Timeout:  o.Timeout,
		// 安全要求：无论用户传什么，这里都强制只读。
		ReadOnly: true,
	}, nil
}
