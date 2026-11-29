package driver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// 本文件用一个“假 SQL 驱动”制造可控 panic：
// 它实现了 database/sql/driver 的 Driver / Conn / Rows 接口，
// 其中 Rows.Next 一定会 panic，用来验证各 SQL 驱动的 recover 逻辑。
var (
	// sync.Once 保证 sql.Register 只执行一次（重复注册同名驱动会 panic）。
	panicDriverOnce sync.Once
	// atomic.Bool 可安全记录 Rows.Close 是否被调用（可能跨 goroutine）。
	panicRowsClosed atomic.Bool
)

type panicTestDriver struct{}

func (panicTestDriver) Open(string) (driver.Conn, error) { return panicTestConn{}, nil }

type panicTestConn struct{}

func (panicTestConn) Prepare(string) (driver.Stmt, error) { return nil, io.EOF }
func (panicTestConn) Close() error                        { return nil }
func (panicTestConn) Begin() (driver.Tx, error)           { return nil, io.EOF }
func (panicTestConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return panicTestRows{}, nil
}

type panicTestRows struct{}

func (panicTestRows) Columns() []string { return []string{"x"} }
func (panicTestRows) Close() error {
	panicRowsClosed.Store(true)
	return nil
}
func (panicTestRows) Next([]driver.Value) error { panic("boom from rows.Next") }

// newPanicDB 注册假驱动并打开一个 *sql.DB。
func newPanicDB(t *testing.T) *sql.DB {
	t.Helper()
	panicDriverOnce.Do(func() { sql.Register("dbcli_panic_test", panicTestDriver{}) })
	db, err := sql.Open("dbcli_panic_test", "")
	if err != nil {
		t.Fatalf("open panic test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// t.Run 创建子测试（subtest），表驱动地覆盖三种 SQL 驱动。
func TestSQLDriversRecoverExecPanic(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		make func(*sql.DB) Driver
	}{
		{"mysql", func(db *sql.DB) Driver { return &MySQL{db: db} }},
		{"pgsql", func(db *sql.DB) Driver { return &Postgres{db: db} }},
		{"sqlite", func(db *sql.DB) Driver { return &SQLite{db: db} }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			panicRowsClosed.Store(false)
			d := tc.make(newPanicDB(t))

			res, err := d.Exec(ctx, "select 1", 10)
			if res != nil {
				t.Fatalf("result = %#v, want nil", res)
			}
			var ce *CLIError
			if !errors.As(err, &ce) {
				t.Fatalf("expected *CLIError, got %v", err)
			}
			if ce.Code != CodeInternal {
				t.Fatalf("code = %s, want %s", ce.Code, CodeInternal)
			}
			if !strings.Contains(ce.Message, "driver panic") {
				t.Fatalf("message = %q", ce.Message)
			}
			if !panicRowsClosed.Load() {
				t.Fatal("rows.Close must run before panic recovery")
			}
		})
	}
}

func TestRedisExecRecoversPanic(t *testing.T) {
	// An uninitialized client makes go-redis panic on use; Exec must convert it
	// into a structured INTERNAL error instead of crashing.
	res, err := (&Redis{}).Exec(context.Background(), "PING", 10)
	if res != nil {
		t.Fatalf("result = %#v, want nil", res)
	}
	var ce *CLIError
	if !errors.As(err, &ce) || ce.Code != CodeInternal {
		t.Fatalf("expected INTERNAL *CLIError, got %v", err)
	}
	if !strings.Contains(ce.Message, "driver panic") {
		t.Fatalf("message = %q", ce.Message)
	}
}

func TestCloseBeforeOpen(t *testing.T) {
	for _, d := range []Driver{&MySQL{}, &Postgres{}, &Redis{}, &SQLite{}} {
		if err := d.Close(); err != nil {
			t.Fatalf("%T.Close() = %v, want nil", d, err)
		}
	}
}
