// Package cmd 中的 help.go 负责 --help / --schema 的 JSON 与文本输出。
package cmd

import (
	"encoding/json"
	"fmt"
	"io"

	"dbcli/internal/config"
)

// Version 是 CLI 版本号，--help / --schema 都从这里取值。
const Version = "0.3.0"

const usageLine = "dbcli --type <type> [--host <host>] [--port <port>] [--user <user>] [--pwd <pwd>] [--database <db>] --query <query>"

// 包级变量：errorCodes 是切片，exitCodes 是 map（键值对）。
// 它们与 --help 输出保持一致，修改时要同步。
var errorCodes = []string{
	"INVALID_ARGS",
	"CONN_REFUSED",
	"CONN_TIMEOUT",
	"AUTH_FAILED",
	"QUERY_SYNTAX",
	"QUERY_DENIED",
	"QUERY_TIMEOUT",
	"ROW_LIMIT",
	"INTERNAL",
}

var exitCodes = map[string]string{
	"0": "success",
	"1": "business error",
	"2": "invalid args",
}

// helpArg 描述一个参数的机器可读元数据。
//
// `json:"..."` 标签决定 JSON 字段名；omitempty 表示零值时省略该字段。
// any 可以存放任意类型，这里用于 default（可能是 int/string/bool）。
type helpArg struct {
	Name          string         `json:"name"`
	Alias         string         `json:"alias,omitempty"`
	Required      bool           `json:"required"`
	Type          string         `json:"type"`
	Enum          []string       `json:"enum,omitempty"`
	Default       any            `json:"default,omitempty"`
	DefaultByType map[string]any `json:"default_by_type,omitempty"`
	Description   string         `json:"description"`
}

type helpExample struct {
	Description string `json:"description"`
	Cmd         string `json:"cmd"`
}

// helpDoc 是 --help 的 JSON 顶层结构。
type helpDoc struct {
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Description  string            `json:"description"`
	Usage        string            `json:"usage"`
	Args         []helpArg         `json:"args"`
	Examples     []helpExample     `json:"examples"`
	OutputSchema map[string]any    `json:"output_schema"`
	ErrorCodes   []string          `json:"error_codes"`
	ExitCodes    map[string]string `json:"exit_codes"`
}

// schemaDoc 是 --schema 的 JSON 结构，比 help 更“纯”，不含示例散文。
type schemaDoc struct {
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Types        []string          `json:"types"`
	Args         []helpArg         `json:"args"`
	OutputFormat string            `json:"output_format"`
	ErrorCodes   []string          `json:"error_codes"`
	ExitCodes    map[string]string `json:"exit_codes"`
}

// argDocs 返回全部参数元数据；--help 与 --schema 共用，保证契约一致。
func argDocs() []helpArg {
	return []helpArg{
		{Name: "type", Alias: "-t", Required: true, Type: "enum", Enum: []string{"mysql", "pgsql", "redis", "sqlite"}, Description: "Database type (postgres is accepted as alias of pgsql)"},
		{Name: "host", Alias: "-H", Required: false, Type: "string", Description: "Hostname or IP (required for mysql/pgsql/redis, ignored for sqlite)"},
		{Name: "port", Alias: "-P", Required: false, Type: "int", DefaultByType: map[string]any{"mysql": 3306, "pgsql": 5432, "redis": 6379}, Description: "Port (not used for sqlite)"},
		{Name: "user", Alias: "-u", Required: false, Type: "string", DefaultByType: map[string]any{"redis": "default"}, Description: "Username (not used for sqlite)"},
		{Name: "pwd", Required: false, Type: "string", Description: "Password. NOT RECOMMENDED. Prefer DBCLI_PWD env or --pwd-file or --pwd -"},
		{Name: "pwd-file", Required: false, Type: "string", Description: "Read password from file (trailing newline stripped)"},
		{Name: "database", Alias: "-d", Required: false, Type: "string", Description: "Database name (MySQL/PostgreSQL) or SQLite database file path (required for sqlite)"},
		{Name: "db", Required: false, Type: "int", Default: 0, Description: "Redis logical DB index"},
		{Name: "query", Alias: "-q", Required: true, Type: "string", Description: "SQL statement (mysql/pgsql/sqlite) or Redis read command (redis); must be read-only"},
		{Name: "sql", Required: false, Type: "string", Description: "Alias of --query"},
		{Name: "format", Required: false, Type: "enum", Enum: []string{"json", "table"}, Default: "json", Description: "Output format"},
		{Name: "max-rows", Required: false, Type: "int", Default: config.DefaultMaxRows, Description: fmt.Sprintf("Max rows to return (1-%d)", config.MaxRowsLimit)},
		{Name: "timeout", Required: false, Type: "int", Default: config.DefaultTimeout, Description: fmt.Sprintf("Timeout in seconds (1-%d)", config.TimeoutLimit)},
		{Name: "read-only", Required: false, Type: "bool", Default: true, Description: "Always enforced (kept for compatibility); write statements return QUERY_DENIED with error.manual_sql"},
		{Name: "help", Alias: "-h", Required: false, Type: "bool", Default: false, Description: "Print help. JSON when stdout is not a TTY"},
		{Name: "schema", Required: false, Type: "bool", Default: false, Description: "Print machine-readable schema and exit"},
	}
}

// buildHelpDoc 组装 --help 的 JSON 文档。
func buildHelpDoc() helpDoc {
	return helpDoc{
		Name:        "dbcli",
		Version:     Version,
		Description: "Universal database query CLI for AI agents. Supports MySQL, PostgreSQL, Redis, SQLite.",
		Usage:       usageLine,
		Args:        argDocs(),
		Examples: []helpExample{
			{Description: "MySQL: query current time", Cmd: `dbcli --type mysql --host 127.0.0.1 --port 3306 --user root --pwd $DBCLI_PWD --database app --query "select now()"`},
			{Description: "PostgreSQL: query current time", Cmd: `dbcli --type pgsql --host 127.0.0.1 --port 5432 --user postgres --pwd $DBCLI_PWD --database app --query "select now()"`},
			{Description: "Redis: read a hash", Cmd: `dbcli --type redis --host 127.0.0.1 --port 6379 --pwd $DBCLI_PWD --db 0 --query "HGETALL user:1"`},
			{Description: "SQLite: query current time", Cmd: `dbcli --type sqlite --database ./app.db --query "select datetime('now')"`},
		},
		OutputSchema: map[string]any{
			"success_sql": map[string]any{
				"ok":         true,
				"type":       "mysql",
				"columns":    []string{"now()"},
				"rows":       [][]string{{"2026-11-29 10:00:00"}},
				"row_count":  1,
				"truncated":  false,
				"elapsed_ms": 3,
			},
			"success_redis": map[string]any{
				"ok":         true,
				"type":       "redis",
				"result":     map[string]string{"field1": "v1", "field2": "v2"},
				"truncated":  false,
				"elapsed_ms": 1,
			},
			"error": map[string]any{
				"ok": false,
				"error": map[string]string{
					"code":       "CONN_REFUSED",
					"message":    "...",
					"suggestion": "...",
				},
			},
			"write_denied": map[string]any{
				"ok": false,
				"error": map[string]string{
					"code":       "QUERY_DENIED",
					"message":    "statement UPDATE is not allowed in read-only mode (...)",
					"suggestion": "dbcli 为只读工具，已阻止修改数据；请将 error.manual_sql 交给用户手动执行",
					"manual_sql": "UPDATE users SET name = 'x' WHERE id = 1",
				},
			},
		},
		ErrorCodes: errorCodes,
		ExitCodes:  exitCodes,
	}
}

// printHelp 按规则输出帮助：
// - stdout 是 TTY -> 文本；
// - stdout 非 TTY（Agent 子进程）-> JSON；
// - forceFormat 非空时强制覆盖（json / text / table）。
func printHelp(w io.Writer, forceFormat string, tty bool) int {
	useJSON := !tty
	switch forceFormat {
	case "json":
		useJSON = true
	case "table", "text":
		useJSON = false
	}

	if useJSON {
		writeIndentedJSON(w, buildHelpDoc())
		return 0
	}

	// textHelp 是格式化字符串，只有一个 %s 占位符，对应 Version。
	fmt.Fprintf(w, textHelp, Version)
	return 0
}

// printSchema 始终输出 JSON，不受 TTY 影响。
func printSchema(w io.Writer) int {
	writeIndentedJSON(w, schemaDoc{
		Name:         "dbcli",
		Version:      Version,
		Types:        []string{"mysql", "pgsql", "redis", "sqlite"},
		Args:         argDocs(),
		OutputFormat: "json",
		ErrorCodes:   errorCodes,
		ExitCodes:    exitCodes,
	})
	return 0
}

// writeIndentedJSON 输出带两空格缩进的 JSON。
// SetEscapeHTML(false) 避免把 < > & 转义成 \u003c 等，方便人读。
func writeIndentedJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// textHelp 是文本版帮助模板。
//
// Go 的原始字符串用反引号 ` 包裹，里面可以写双引号和换行，不必转义。
// 模板末尾用 ` + "`..." + ` 的方式拼接，是为了在原始字符串中插入反引号。
const textHelp = `dbcli v%s — Universal database query CLI for AI agents

USAGE
  dbcli --type <type> [--host <host>] [--port <port>] [--user <user>] [--pwd <pwd>] [--database <db>] --query <query>

TYPES
  mysql     MySQL         default port 3306
  pgsql     PostgreSQL    default port 5432  (alias: postgres)
  redis     Redis         default port 6379
  sqlite    SQLite        file-based, no host/port; use --database <file>

ARGS
  -t, --type       enum     required   mysql | pgsql | redis | sqlite
  -H, --host       string   optional   required for mysql/pgsql/redis; ignored for sqlite
  -P, --port       int      optional   default per type (3306/5432/6379); ignored for sqlite
  -u, --user       string   optional   redis default: "default"; ignored for sqlite
      --pwd        string   optional   NOT RECOMMENDED; prefer DBCLI_PWD / --pwd-file / --pwd -
      --pwd-file   string   optional   read password from file
  -d, --database   string   optional   MySQL/PostgreSQL database name, or SQLite file path (required for sqlite)
      --db         int      optional   redis logical DB, default 0
  -q, --query      string   required   SQL (read-only) or Redis read command
      --sql        string   optional   alias of --query
      --format     enum     optional   json (default) | table
      --max-rows   int      optional   default 1000, max 10000
      --timeout    int      optional   seconds, default 30, max 300
      --read-only  bool     optional   always enforced; kept for compatibility
  -h, --help       bool     optional   print help (JSON when not a TTY)
      --schema     bool     optional   print machine-readable schema and exit

EXAMPLES
  MySQL:  dbcli -t mysql  -H 127.0.0.1 -P 3306 -u root     --pwd $DBCLI_PWD -d app -q "select now()"
  PgSQL:  dbcli -t pgsql  -H 127.0.0.1 -P 5432 -u postgres --pwd $DBCLI_PWD -d app -q "select now()"
  Redis:  dbcli -t redis  -H 127.0.0.1 -P 6379              --pwd $DBCLI_PWD --db 0 -q "HGETALL user:1"
  SQLite: dbcli -t sqlite --database ./app.db -q "select datetime('now')"

OUTPUT (default JSON)
  success (sql):   {"ok":true,"type":"mysql","columns":[...],"rows":[[...]],"row_count":1,"truncated":false,"elapsed_ms":3}
  success (redis): {"ok":true,"type":"redis","result":...,"truncated":false,"elapsed_ms":1}
  error:           {"ok":false,"error":{"code":"CONN_REFUSED","message":"...","suggestion":"..."}}
  write denied:    {"ok":false,"error":{"code":"QUERY_DENIED","message":"...","suggestion":"...","manual_sql":"UPDATE ..."}}
                   dbcli never executes writes; show manual_sql to the user instead.

ERROR CODES
  INVALID_ARGS  CONN_REFUSED  CONN_TIMEOUT  AUTH_FAILED  QUERY_SYNTAX
  QUERY_DENIED  QUERY_TIMEOUT ROW_LIMIT     INTERNAL

EXIT CODES
  0 success   1 business error   2 invalid args

Run ` + "`dbcli --schema`" + ` for a strict machine-readable contract.
`
