// Package driver 定义数据库驱动的统一抽象、查询结果结构与错误模型。
//
// Go 的接口是“隐式实现”的：某个类型只要实现了接口里的全部方法，
// 就算实现了该接口，不需要像 Java 那样写 implements。
package driver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"

	"dbcli/internal/config"
)

// 错误码常量组。导出常量首字母大写，其他包可用 driver.CodeInvalidArgs 访问。
const (
	CodeInvalidArgs  = "INVALID_ARGS"
	CodeConnRefused  = "CONN_REFUSED"
	CodeConnTimeout  = "CONN_TIMEOUT"
	CodeAuthFailed   = "AUTH_FAILED"
	CodeQuerySyntax  = "QUERY_SYNTAX"
	CodeQueryDenied  = "QUERY_DENIED"
	CodeQueryTimeout = "QUERY_TIMEOUT"
	CodeRowLimit     = "ROW_LIMIT"
	CodeInternal     = "INTERNAL"
)

// CLIError 是返回给 Agent 的结构化错误。
//
// 结构体字段后面的反引号内容是 struct tag，encoding/json 会读取它，
// 决定字段在 JSON 中的名字（例如 Code -> "code"）。
type CLIError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion"`
	// ManualSQL 在写操作被拦截时携带原始 SQL，供用户手动执行。
	// omitempty 表示空字符串时 JSON 中不输出该字段。
	ManualSQL string `json:"manual_sql,omitempty"`
}

// Error 方法让 *CLIError 实现内置的 error 接口。
//
// Go 的 error 接口只有一个方法：Error() string。
// 任何类型只要实现它，就能作为 error 返回。
func (e *CLIError) Error() string {
	if e.Suggestion != "" {
		return e.Code + ": " + e.Message + " (" + e.Suggestion + ")"
	}
	return e.Code + ": " + e.Message
}

// New 构造一个 CLIError，返回指针 *CLIError。
func New(code, message, suggestion string) *CLIError {
	return &CLIError{Code: code, Message: message, Suggestion: suggestion}
}

// panicError 把 recover() 捕获到的 panic 值转成结构化错误。
// any 是 interface{} 的别名（Go 1.18+），可以装任意类型的值。
func panicError(r any) *CLIError {
	return New(CodeInternal, fmt.Sprintf("driver panic: %v", r), "内部错误；请重试，若持续出现请反馈")
}

// Result 是所有驱动共享的查询结果。
//
// []any 表示元素类型为任意值的切片；[][]any 是“二维切片”，即多行多列。
// omitempty 对切片表示“长度为 0 时不输出”，对 bool 不生效。
type Result struct {
	Columns   []string `json:"columns,omitempty"`
	Rows      [][]any  `json:"rows,omitempty"`
	RowCount  int      `json:"row_count,omitempty"`
	Truncated bool     `json:"truncated"`
	Raw       any      `json:"result,omitempty"` // Redis 专用
	ElapsedMS int64    `json:"elapsed_ms"`
}

// Driver 是 MySQL / PostgreSQL / Redis / SQLite 的共同接口。
//
// - ctx：上下文，用于超时与取消；
// - cfg 按值传递，函数内改不到调用方的配置；
// - Exec 返回结果指针和 error。
//
// 注意：接口方法里写的是 `*MySQL` 等指针接收者，因此值类型本身不算实现。
type Driver interface {
	Open(ctx context.Context, cfg config.Config) error
	Exec(ctx context.Context, query string, maxRows int) (*Result, error)
	Close() error
}

// NewForType 根据类型名创建驱动。
//
// 返回 Driver 接口：调用方只看到接口方法，不关心具体实现。
// 如果返回具体类型 *MySQL，就没法统一放进一个变量里。
func NewForType(typ string) (Driver, error) {
	switch typ {
	case "mysql":
		return &MySQL{}, nil
	case "pgsql":
		return &Postgres{}, nil
	case "redis":
		return &Redis{}, nil
	case "sqlite":
		return &SQLite{}, nil
	}
	return nil, New(CodeInvalidArgs, fmt.Sprintf("unsupported type %q", typ), "run dbcli --help")
}

// scanRows 由三个 SQL 驱动共享：把 *sql.Rows 转成统一的 *Result。
//
// database/sql 的 Scan 需要传入一组“目标变量指针”。因为列数和类型在编译期未知，
// 这里创建 []any 和对应的指针切片 ptrs，再把 ptrs... 展开传给 Scan。
func scanRows(rows *sql.Rows, maxRows int) (*Result, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, New(CodeInternal, err.Error(), "")
	}

	// make 用于创建切片/映射：make([][]any, 0) 表示长度 0、容量默认的二维切片。
	res := &Result{Columns: cols, Rows: make([][]any, 0)}

	vals := make([]any, len(cols)) // 每一列的临时值
	ptrs := make([]any, len(cols)) // 每一列对应的指针
	for i := range vals {
		ptrs[i] = &vals[i] // & 取地址，得到 *any
	}

	// rows.Next() 每次把游标移到下一行，返回 false 表示没有更多行。
	for rows.Next() {
		// 已经收集到上限，但仍有下一行 -> 标记截断并停止。
		if len(res.Rows) >= maxRows {
			res.Truncated = true
			break
		}
		// Scan 把当前行写入 ptrs 指向的变量；ptrs... 是“展开切片作为可变参数”。
		if err := rows.Scan(ptrs...); err != nil {
			return nil, New(CodeInternal, err.Error(), "")
		}
		row := make([]any, len(cols))
		for i, v := range vals {
			row[i] = convertValue(v)
		}
		res.Rows = append(res.Rows, row)
	}
	// 遍历结束后必须检查 rows.Err()，网络/协议错误可能在这里暴露。
	if err := rows.Err(); err != nil {
		return nil, New(CodeInternal, err.Error(), "")
	}
	res.RowCount = len(res.Rows)
	return res, nil
}

// convertValue 统一处理 database/sql 返回的动态类型。
//
// `switch t := v.(type)` 是类型 switch：按动态类型分支，t 在该分支里是对应类型。
func convertValue(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case []byte:
		// 很多驱动把文本列返回为 []byte，这里转成 string。
		return string(t)
	case time.Time:
		// 统一时间格式，避免 JSON 输出 RFC3339 或带时区后缀。
		return t.Format("2006-01-02 15:04:05")
	default:
		return v
	}
}

// classifyNet 把网络层错误映射为 CONN_* / QUERY_* 错误码。
//
// errors.Is 用于判断错误链中是否包含某个哨兵错误（类似“是不是这个错误”），
// 比直接比较 err == xxx 更可靠，因为驱动可能包装了多层错误。
func classifyNet(err error, stage string) *CLIError {
	msg := err.Error()
	lower := strings.ToLower(msg)

	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled) ||
		strings.Contains(lower, "i/o timeout") ||
		strings.Contains(lower, "timeout") {
		if stage == "exec" {
			return New(CodeQueryTimeout, msg, "增大 --timeout 或优化查询")
		}
		return New(CodeConnTimeout, msg, "检查 --host/--port 网络是否可达，或增大 --timeout")
	}

	// syscall.ECONNREFUSED 是“连接被拒绝”的系统错误码。
	if errors.Is(err, syscall.ECONNREFUSED) ||
		strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "actively refused") ||
		strings.Contains(lower, "no connection could be made") {
		return New(CodeConnRefused, msg, "检查 --host/--port 是否正确，数据库是否已启动")
	}

	if strings.Contains(lower, "no such host") || strings.Contains(lower, "dns") {
		return New(CodeConnRefused, msg, "检查 --host 是否正确（域名解析失败）")
	}

	if stage == "open" {
		return New(CodeConnRefused, msg, "检查 --host/--port 是否正确，数据库是否已启动")
	}
	return New(CodeInternal, msg, "")
}
