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

// Error codes. Keep in sync with --help / --schema output.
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

// CLIError is the structured error returned to the agent.
type CLIError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion"`
	// ManualSQL carries the blocked statement when the query would modify
	// data, so the agent can hand it to the user for manual execution.
	ManualSQL string `json:"manual_sql,omitempty"`
}

func (e *CLIError) Error() string {
	if e.Suggestion != "" {
		return e.Code + ": " + e.Message + " (" + e.Suggestion + ")"
	}
	return e.Code + ": " + e.Message
}

// New builds a CLIError.
func New(code, message, suggestion string) *CLIError {
	return &CLIError{Code: code, Message: message, Suggestion: suggestion}
}

// panicError converts an unexpected driver panic into a structured error.
func panicError(r any) *CLIError {
	return New(CodeInternal, fmt.Sprintf("driver panic: %v", r), "内部错误；请重试，若持续出现请反馈")
}

// Result is the unified query result.
type Result struct {
	Columns   []string `json:"columns,omitempty"`
	Rows      [][]any  `json:"rows,omitempty"`
	RowCount  int      `json:"row_count,omitempty"`
	Truncated bool     `json:"truncated"`
	Raw       any      `json:"result,omitempty"` // Redis only
	ElapsedMS int64    `json:"elapsed_ms"`
}

// Driver is the common abstraction over MySQL / PostgreSQL / Redis.
type Driver interface {
	Open(ctx context.Context, cfg config.Config) error
	Exec(ctx context.Context, query string, maxRows int) (*Result, error)
	Close() error
}

// NewForType returns the driver for a normalized type.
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

// scanRows is shared by the SQL drivers. It copies column names, handles NULL
// (via *any), converts []byte to string and time.Time to a stable text form.
func scanRows(rows *sql.Rows, maxRows int) (*Result, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, New(CodeInternal, err.Error(), "")
	}
	res := &Result{Columns: cols, Rows: make([][]any, 0)}

	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}

	for rows.Next() {
		if len(res.Rows) >= maxRows {
			res.Truncated = true
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, New(CodeInternal, err.Error(), "")
		}
		row := make([]any, len(cols))
		for i, v := range vals {
			row[i] = convertValue(v)
		}
		res.Rows = append(res.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, New(CodeInternal, err.Error(), "")
	}
	res.RowCount = len(res.Rows)
	return res, nil
}

func convertValue(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case []byte:
		return string(t)
	case time.Time:
		return t.Format("2006-01-02 15:04:05")
	default:
		return v
	}
}

// classifyNet maps transport-level errors to CONN_*/QUERY_* codes.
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
