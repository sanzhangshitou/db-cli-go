package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"dbcli/internal/config"
	"dbcli/internal/driver"
)

// cliSQLResult / cliErrorResult 只用于测试：把 CLI 的 JSON 输出反序列化成结构体。
// 字段 tag 必须和实际 JSON 字段名一致。
type cliSQLResult struct {
	OK        bool     `json:"ok"`
	Type      string   `json:"type"`
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	RowCount  int      `json:"row_count"`
	Truncated bool     `json:"truncated"`
	ElapsedMS int64    `json:"elapsed_ms"`
}

type cliErrorResult struct {
	OK    bool `json:"ok"`
	Error struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		Suggestion string `json:"suggestion"`
		ManualSQL  string `json:"manual_sql"`
	} `json:"error"`
}

// runCLI 用内存缓冲区代替真实 stdin/stdout，避免测试污染终端。
// args ...string 是可变参数，调用时可以直接传多个字符串。
func runCLI(args ...string) (int, string) {
	var out, errOut bytes.Buffer
	code := Run(args, strings.NewReader(""), &out, &errOut)
	return code, out.String()
}

// decodeCLIJSON 统一解析 JSON；失败时 t.Fatalf 会立即终止当前测试。
// t.Helper() 让报错行号指向调用方，而不是这个辅助函数内部。
func decodeCLIJSON(t *testing.T, raw string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		t.Fatalf("invalid JSON output %q: %v", raw, err)
	}
}

// seedSQLite 直接通过驱动写入测试数据。
// CLI 本身是只读的，所以不能通过 Run() 建表/插入，只能绕过 CLI 用驱动造数据。
func seedSQLite(t *testing.T, dbPath string, stmts ...string) {
	t.Helper()
	d := &driver.SQLite{}
	// 注意 ReadOnly 未设置，零值为 false，因此允许写入。
	cfg := config.Config{Type: "sqlite", Database: dbPath, MaxRows: 1000, Timeout: 10}
	if err := d.Open(context.Background(), cfg); err != nil {
		t.Fatalf("seed open: %v", err)
	}
	// defer 在函数返回时关闭驱动；这里用匿名函数是为了忽略 Close 的返回值。
	defer func() { _ = d.Close() }()
	for _, stmt := range stmts {
		if _, err := d.Exec(context.Background(), stmt, 1000); err != nil {
			t.Fatalf("seed exec %q: %v", stmt, err)
		}
	}
}

func TestRunHelpAndSchemaIncludeSQLite(t *testing.T) {
	code, out := runCLI("--help")
	if code != 0 {
		t.Fatalf("--help exit = %d, want 0", code)
	}
	var help struct {
		Args []struct {
			Name        string   `json:"name"`
			Enum        []string `json:"enum"`
			Default     any      `json:"default"`
			Description string   `json:"description"`
		} `json:"args"`
		ErrorCodes []string `json:"error_codes"`
	}
	decodeCLIJSON(t, out, &help)
	var typeEnum []string
	allowOpsDoc := false
	for _, a := range help.Args {
		if a.Name == "type" {
			typeEnum = a.Enum
		}
		if a.Name == "read-only" && a.Default != true {
			t.Fatalf("--help read-only default = %v, want true", a.Default)
		}
		if a.Name == "allow-ops" {
			allowOpsDoc = true
			if a.Default != "read-only" {
				t.Fatalf("--help allow-ops default = %v, want read-only", a.Default)
			}
			if !strings.Contains(strings.ToUpper(a.Description), "READ-ONLY") {
				t.Fatalf("--help allow-ops must state default read-only: %q", a.Description)
			}
		}
	}
	if !allowOpsDoc {
		t.Fatal("--help missing allow-ops arg")
	}
	if !contains(typeEnum, "sqlite") {
		t.Fatalf("--help type enum missing sqlite: %v", typeEnum)
	}
	if len(help.ErrorCodes) == 0 {
		t.Fatal("--help missing error_codes")
	}

	code, out = runCLI("--schema")
	if code != 0 {
		t.Fatalf("--schema exit = %d, want 0", code)
	}
	var schema struct {
		Types []string `json:"types"`
	}
	decodeCLIJSON(t, out, &schema)
	if !contains(schema.Types, "sqlite") {
		t.Fatalf("--schema types missing sqlite: %v", schema.Types)
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func TestRunSQLiteEndToEnd(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "app.db")
	seedSQLite(t, dbPath,
		"create table t(id integer primary key, name text, note text)",
		"insert into t(id, name, note) values (1,'alice',null),(2,'bob','n'),(3,'carol','c'),(4,'dave','d'),(5,'eve','e')")

	// host/port are ignored for sqlite and no --read-only flag is needed.
	code, out := runCLI("-t", "sqlite", "-d", dbPath, "-H", "ignored", "-P", "1234",
		"-q", "select id, name, note from t order by id", "--max-rows", "3")
	if code != 0 {
		t.Fatalf("select exit = %d, output = %s", code, out)
	}
	var res cliSQLResult
	decodeCLIJSON(t, out, &res)
	if !res.OK || res.Type != "sqlite" {
		t.Fatalf("unexpected result: %s", out)
	}
	if len(res.Rows) != 3 || res.RowCount != 3 || !res.Truncated {
		t.Fatalf("expected 3 truncated rows, got %s", out)
	}
	if len(res.Columns) != 3 || res.Columns[0] != "id" {
		t.Fatalf("unexpected columns: %v", res.Columns)
	}
	if res.Rows[0][1] != "alice" {
		t.Fatalf("unexpected first row: %v", res.Rows[0])
	}
	if res.Rows[0][2] != nil {
		t.Fatalf("expected NULL note for alice, got %v", res.Rows[0][2])
	}
	if res.Rows[1][2] != "n" {
		t.Fatalf("expected note 'n' for bob, got %v", res.Rows[1][2])
	}

	code, out = runCLI("-t", "sqlite", "-d", dbPath,
		"-q", "select count(*) as c from t")
	if code != 0 {
		t.Fatalf("count exit = %d, output = %s", code, out)
	}
	var count cliSQLResult
	decodeCLIJSON(t, out, &count)
	if len(count.Rows) != 1 || count.Rows[0][0] != float64(5) {
		t.Fatalf("unexpected count: %s", out)
	}

	code, out = runCLI("-t", "sqlite", "-d", dbPath,
		"-q", "select name from t where id = 1", "--format", "table")
	if code != 0 || !strings.Contains(out, "alice") {
		t.Fatalf("table output exit = %d, output = %s", code, out)
	}
}

func TestRunAlwaysReadOnlyReturnsManualSQL(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "app.db")
	seedSQLite(t, dbPath,
		"create table t(id integer primary key, name text)",
		"insert into t(id, name) values (1, 'alice')")

	write := "update t set name = 'hacked' where id = 1"
	code, out := runCLI("-t", "sqlite", "-d", dbPath, "-q", write)
	if code != 1 {
		t.Fatalf("write exit = %d, want 1, output = %s", code, out)
	}
	var e cliErrorResult
	decodeCLIJSON(t, out, &e)
	if e.OK || e.Error.Code != "QUERY_DENIED" {
		t.Fatalf("expected QUERY_DENIED, got %s", out)
	}
	if e.Error.ManualSQL != write {
		t.Fatalf("manual_sql = %q, want %q", e.Error.ManualSQL, write)
	}

	// The blocked statement must not have been executed.
	code, out = runCLI("-t", "sqlite", "-d", dbPath, "-q", "select name from t")
	if code != 0 {
		t.Fatalf("select exit = %d, output = %s", code, out)
	}
	var res cliSQLResult
	decodeCLIJSON(t, out, &res)
	if len(res.Rows) != 1 || res.Rows[0][0] != "alice" {
		t.Fatalf("write was executed unexpectedly: %s", out)
	}
}

// TestRunAllowOps 验证 --allow-ops 对 SQLite 的端到端放行与类别隔离。
func TestRunAllowOps(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "app.db")
	seedSQLite(t, dbPath,
		"create table t(id integer primary key, name text)",
		"insert into t(id, name) values (1, 'alice')")

	// 默认只读：DML 被拒绝（已有用例覆盖），这里验证放行后可以执行。
	code, out := runCLI("-t", "sqlite", "-d", dbPath, "--allow-ops", "dml",
		"-q", "insert into t(id, name) values (2, 'bob')")
	if code != 0 {
		t.Fatalf("allow dml insert exit = %d, output = %s", code, out)
	}

	code, out = runCLI("-t", "sqlite", "-d", dbPath, "-q", "select name from t order by id")
	if code != 0 {
		t.Fatalf("select exit = %d, output = %s", code, out)
	}
	var res cliSQLResult
	decodeCLIJSON(t, out, &res)
	if len(res.Rows) != 2 || res.Rows[1][0] != "bob" {
		t.Fatalf("insert was not executed: %s", out)
	}

	// dml 不包含 ddl：建表仍被拒绝。
	code, out = runCLI("-t", "sqlite", "-d", dbPath, "--allow-ops", "dml",
		"-q", "create table x(id integer)")
	if code != 1 {
		t.Fatalf("ddl with dml exit = %d, want 1, output = %s", code, out)
	}
	var e cliErrorResult
	decodeCLIJSON(t, out, &e)
	if e.Error.Code != "QUERY_DENIED" || e.Error.ManualSQL == "" {
		t.Fatalf("expected QUERY_DENIED with manual_sql, got %s", out)
	}

	// all 放开 DDL。
	code, out = runCLI("-t", "sqlite", "-d", dbPath, "--allow-ops", "all",
		"-q", "create table x(id integer)")
	if code != 0 {
		t.Fatalf("ddl with all exit = %d, output = %s", code, out)
	}

	// 非法取值属于参数错误。
	code, out = runCLI("-t", "sqlite", "-d", dbPath, "--allow-ops", "bogus", "-q", "select 1")
	if code != 2 {
		t.Fatalf("invalid allow-ops exit = %d, want 2, output = %s", code, out)
	}
}

func TestRunSQLiteErrors(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "app.db")
	seedSQLite(t, dbPath, "create table t(id integer primary key, name text)")

	cases := []struct {
		name       string
		args       []string
		wantExit   int
		wantCode   string
		wantManual bool
	}{
		{
			name:     "missing database",
			args:     []string{"-t", "sqlite", "-q", "select 1"},
			wantExit: 2,
			wantCode: "INVALID_ARGS",
		},
		{
			name:     "bad sql",
			args:     []string{"-t", "sqlite", "-d", dbPath, "-q", "select * from nope"},
			wantExit: 1,
			wantCode: "QUERY_SYNTAX",
		},
		{
			name:       "write denied without flag",
			args:       []string{"-t", "sqlite", "-d", dbPath, "-q", "insert into t values (1, 'x')"},
			wantExit:   1,
			wantCode:   "QUERY_DENIED",
			wantManual: true,
		},
		{
			name: "missing file in read-only mode",
			args: []string{"-t", "sqlite", "-d", filepath.Join(t.TempDir(), "missing.db"),
				"-q", "select 1"},
			wantExit: 2,
			wantCode: "INVALID_ARGS",
		},
		{
			name:     "max rows over limit",
			args:     []string{"-t", "sqlite", "-d", dbPath, "-q", "select 1", "--max-rows", "10001"},
			wantExit: 2,
			wantCode: "INVALID_ARGS",
		},
		{
			name:     "timeout over limit",
			args:     []string{"-t", "sqlite", "-d", dbPath, "-q", "select 1", "--timeout", "301"},
			wantExit: 2,
			wantCode: "INVALID_ARGS",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out := runCLI(tc.args...)
			if code != tc.wantExit {
				t.Fatalf("exit = %d, want %d, output = %s", code, tc.wantExit, out)
			}
			var e cliErrorResult
			decodeCLIJSON(t, out, &e)
			if e.OK || e.Error.Code != tc.wantCode {
				t.Fatalf("error code = %q, want %q, output = %s", e.Error.Code, tc.wantCode, out)
			}
			if e.Error.Message == "" || e.Error.Suggestion == "" {
				t.Fatalf("error envelope missing message/suggestion: %s", out)
			}
			if tc.wantManual && e.Error.ManualSQL == "" {
				t.Fatalf("expected manual_sql in error, got %s", out)
			}
		})
	}
}

func TestRecoverPanic(t *testing.T) {
	var out bytes.Buffer
	code := 0
	func() {
		defer recoverPanic(&out, &code)
		panic("boom")
	}()

	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	var e cliErrorResult
	decodeCLIJSON(t, out.String(), &e)
	if e.OK || e.Error.Code != "INTERNAL" {
		t.Fatalf("expected INTERNAL error, got %s", out.String())
	}
	if !strings.Contains(e.Error.Message, "boom") {
		t.Fatalf("panic value missing from message: %s", out.String())
	}
}

func TestRunHelpShortCircuitsInvalidArgs(t *testing.T) {
	code, out := runCLI("--help", "--type", "oracle", "--database", "x")
	if code != 0 {
		t.Fatalf("--help with invalid args exit = %d, want 0", code)
	}
	var help map[string]any
	decodeCLIJSON(t, out, &help)
	if help["name"] != "dbcli" {
		t.Fatalf("unexpected help output: %s", out)
	}
}
