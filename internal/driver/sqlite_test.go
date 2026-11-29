package driver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dbcli/internal/config"
)

// sqliteTestConfig 构造测试用配置；ReadOnly 由参数控制，方便测试“可写种子数据”。
func sqliteTestConfig(path string, readOnly bool) config.Config {
	return config.Config{
		Type:     "sqlite",
		Database: path,
		Format:   "json",
		MaxRows:  1000,
		Timeout:  10,
		ReadOnly: readOnly,
	}
}

// mustOpenSQLite 封装“打开失败就立刻终止测试”的样板代码。
// t.Cleanup 注册的函数会在当前测试结束时自动执行，适合释放资源。
func mustOpenSQLite(t *testing.T, path string, readOnly bool) *SQLite {
	t.Helper()
	d := &SQLite{}
	if err := d.Open(context.Background(), sqliteTestConfig(path, readOnly)); err != nil {
		t.Fatalf("Open(%q, readOnly=%v): %v", path, readOnly, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// wantCLIError 断言错误是 *CLIError 且错误码匹配。
// errors.As 会沿错误链查找目标类型，比直接类型断言更可靠。
func wantCLIError(t *testing.T, err error, code string) *CLIError {
	t.Helper()
	var ce *CLIError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *CLIError with code %s, got %v", code, err)
	}
	if ce.Code != code {
		t.Fatalf("expected code %s, got %s (%s)", code, ce.Code, ce.Message)
	}
	return ce
}

// t.TempDir() 会为每个测试创建独立临时目录，测试结束后自动删除。
func TestSQLiteExecAndScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	d := mustOpenSQLite(t, path, false)
	ctx := context.Background()

	if _, err := d.Exec(ctx, `create table t (
		id integer primary key,
		name text,
		score real,
		note text,
		data blob
	)`, 1000); err != nil {
		t.Fatalf("create table: %v", err)
	}

	if _, err := d.Exec(ctx, `insert into t(id, name, score, note, data) values
		(1, 'alice', 9.5, null, x'0102'),
		(2, 'bob', 8.0, 'n', null)`, 1000); err != nil {
		t.Fatalf("insert: %v", err)
	}

	res, err := d.Exec(ctx, "select id, name, score, note, data from t order by id", 1000)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(res.Columns) != 5 {
		t.Fatalf("expected 5 columns, got %v", res.Columns)
	}
	for i, want := range []string{"id", "name", "score", "note", "data"} {
		if res.Columns[i] != want {
			t.Fatalf("column %d = %q, want %q", i, res.Columns[i], want)
		}
	}
	if res.RowCount != 2 || len(res.Rows) != 2 || res.Truncated {
		t.Fatalf("unexpected result meta: row_count=%d rows=%d truncated=%v", res.RowCount, len(res.Rows), res.Truncated)
	}
	if res.Rows[0][0] != int64(1) {
		t.Fatalf("id = %#v, want int64(1)", res.Rows[0][0])
	}
	if res.Rows[0][1] != "alice" {
		t.Fatalf("name = %#v, want alice", res.Rows[0][1])
	}
	if res.Rows[0][2] != 9.5 {
		t.Fatalf("score = %#v, want 9.5", res.Rows[0][2])
	}
	if res.Rows[0][3] != nil {
		t.Fatalf("note = %#v, want nil", res.Rows[0][3])
	}
	if res.Rows[0][4] != string([]byte{0x01, 0x02}) {
		t.Fatalf("data = %#v, want blob bytes", res.Rows[0][4])
	}
}

func TestSQLiteMaxRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	d := mustOpenSQLite(t, path, false)
	ctx := context.Background()

	if _, err := d.Exec(ctx, "create table t(id integer primary key)", 1000); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := d.Exec(ctx, "insert into t(id) values (1),(2),(3),(4),(5)", 1000); err != nil {
		t.Fatalf("insert: %v", err)
	}

	res, err := d.Exec(ctx, "select id from t order by id", 3)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(res.Rows) != 3 || res.RowCount != 3 || !res.Truncated {
		t.Fatalf("expected 3 truncated rows, got rows=%d row_count=%d truncated=%v", len(res.Rows), res.RowCount, res.Truncated)
	}
}

func TestSQLiteReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	ctx := context.Background()

	seed := mustOpenSQLite(t, path, false)
	if _, err := seed.Exec(ctx, "create table t(id integer primary key, name text)", 1000); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := seed.Exec(ctx, "insert into t(id, name) values (1, 'alice')", 1000); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("close seed: %v", err)
	}

	ro := mustOpenSQLite(t, path, true)
	res, err := ro.Exec(ctx, "select count(*) from t", 1000)
	if err != nil {
		t.Fatalf("read-only select: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0][0] != int64(1) {
		t.Fatalf("unexpected count result: %#v", res.Rows)
	}

	_, err = ro.Exec(ctx, "insert into t(id, name) values (2, 'bob')", 1000)
	wantCLIError(t, err, CodeQueryDenied)
}

func TestSQLiteCloseReleasesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	d := &SQLite{}
	if err := d.Open(context.Background(), sqliteTestConfig(path, false)); err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := d.Exec(context.Background(), "create table t(id integer)", 10); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// On Windows an open SQLite handle prevents removal, so this verifies the
	// connection was actually released.
	if err := os.Remove(path); err != nil {
		t.Fatalf("database file still locked after Close: %v", err)
	}
}

func TestSQLiteOpenErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("missing database", func(t *testing.T) {
		d := &SQLite{}
		err := d.Open(ctx, sqliteTestConfig("", false))
		wantCLIError(t, err, CodeInvalidArgs)
	})

	t.Run("read-only missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing.db")
		d := &SQLite{}
		err := d.Open(ctx, sqliteTestConfig(path, true))
		wantCLIError(t, err, CodeInvalidArgs)
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("read-only open must not create the database file")
		}
	})

	t.Run("not a database file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "corrupt.db")
		if err := os.WriteFile(path, []byte("this is not a sqlite database"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		d := &SQLite{}
		err := d.Open(ctx, sqliteTestConfig(path, false))
		if err == nil {
			_, err = d.Exec(ctx, "select 1", 10)
			_ = d.Close()
		}
		wantCLIError(t, err, CodeInvalidArgs)
	})
}
