package cmd

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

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
	} `json:"error"`
}

func runCLI(args ...string) (int, string) {
	var out, errOut bytes.Buffer
	code := Run(args, strings.NewReader(""), &out, &errOut)
	return code, out.String()
}

func decodeCLIJSON(t *testing.T, raw string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		t.Fatalf("invalid JSON output %q: %v", raw, err)
	}
}

func TestRunHelpAndSchemaIncludeSQLite(t *testing.T) {
	code, out := runCLI("--help")
	if code != 0 {
		t.Fatalf("--help exit = %d, want 0", code)
	}
	var help struct {
		Args []struct {
			Name string   `json:"name"`
			Enum []string `json:"enum"`
		} `json:"args"`
		ErrorCodes []string `json:"error_codes"`
	}
	decodeCLIJSON(t, out, &help)
	var typeEnum []string
	for _, a := range help.Args {
		if a.Name == "type" {
			typeEnum = a.Enum
		}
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
		Args  []struct {
			Name     string `json:"name"`
			Required bool   `json:"required"`
		} `json:"args"`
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

	code, out := runCLI("-t", "sqlite", "-d", dbPath,
		"-q", "create table t(id integer primary key, name text, note text)")
	if code != 0 {
		t.Fatalf("create table exit = %d, output = %s", code, out)
	}
	var created cliSQLResult
	decodeCLIJSON(t, out, &created)
	if !created.OK || created.Type != "sqlite" {
		t.Fatalf("unexpected create result: %s", out)
	}

	// host/port are ignored for sqlite.
	code, out = runCLI("-t", "sqlite", "-d", dbPath, "-H", "ignored", "-P", "1234",
		"-q", "insert into t(id, name, note) values (1,'alice',null),(2,'bob','n'),(3,'carol','c'),(4,'dave','d'),(5,'eve','e')")
	if code != 0 {
		t.Fatalf("insert exit = %d, output = %s", code, out)
	}

	code, out = runCLI("-t", "sqlite", "-d", dbPath,
		"-q", "select id, name, note from t order by id", "--max-rows", "3")
	if code != 0 {
		t.Fatalf("select exit = %d, output = %s", code, out)
	}
	var res cliSQLResult
	decodeCLIJSON(t, out, &res)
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
		"-q", "select count(*) as c from t", "--read-only")
	if code != 0 {
		t.Fatalf("read-only select exit = %d, output = %s", code, out)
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

func TestRunSQLiteErrors(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "app.db")

	cases := []struct {
		name     string
		args     []string
		wantExit int
		wantCode string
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
			name:     "read-only insert denied",
			args:     []string{"-t", "sqlite", "-d", dbPath, "-q", "insert into t values (1)", "--read-only"},
			wantExit: 1,
			wantCode: "QUERY_DENIED",
		},
		{
			name: "read-only missing file",
			args: []string{"-t", "sqlite", "-d", filepath.Join(t.TempDir(), "missing.db"),
				"-q", "select 1", "--read-only"},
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
		})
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
