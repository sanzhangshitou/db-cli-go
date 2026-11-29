package cmd

import (
	"encoding/json"
	"fmt"
	"io"

	"dbcli/internal/config"
)

// Version is the CLI version reported by --help / --schema.
const Version = "0.3.0"

const usageLine = "dbcli --type <type> [--host <host>] [--port <port>] [--user <user>] [--pwd <pwd>] [--database <db>] --query <query>"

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

type schemaDoc struct {
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Types        []string          `json:"types"`
	Args         []helpArg         `json:"args"`
	OutputFormat string            `json:"output_format"`
	ErrorCodes   []string          `json:"error_codes"`
	ExitCodes    map[string]string `json:"exit_codes"`
}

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

// printHelp writes help in JSON or text form. forceFormat is the explicit
// --format value, or "" when the flag was not provided.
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

	fmt.Fprintf(w, textHelp, Version)
	return 0
}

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

func writeIndentedJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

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
