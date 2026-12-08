package config

import (
	"strings"
	"testing"
)

// validSQLiteOptions 返回一份“最小可用参数”，供各测试复制后修改。
// Go 结构体是值类型，函数返回副本，测试之间不会互相影响。
func validSQLiteOptions() Options {
	return Options{
		Type:     "sqlite",
		Database: "/tmp/app.db",
		Query:    "select 1",
		QuerySet: true,
		Format:   "json",
		MaxRows:  1000,
		Timeout:  30,
	}
}

// 测试函数必须以 Test 开头、接收 *testing.T。
// t.Fatalf 会打印信息并立即结束当前测试。
func TestNormalizeSQLite(t *testing.T) {
	opts := validSQLiteOptions()
	opts.Type = "SQLite"
	opts.Port = 9999
	opts.PortSet = true

	cfg, err := Normalize(opts)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if cfg.Type != "sqlite" {
		t.Fatalf("type = %q, want sqlite", cfg.Type)
	}
	if cfg.Database != "/tmp/app.db" {
		t.Fatalf("database = %q", cfg.Database)
	}
	if cfg.Host != "" || cfg.Port != 0 {
		t.Fatalf("sqlite should ignore host/port, got host=%q port=%d", cfg.Host, cfg.Port)
	}
	if cfg.User != "" {
		t.Fatalf("sqlite should ignore user, got %q", cfg.User)
	}
	if cfg.Query != "select 1" {
		t.Fatalf("query = %q", cfg.Query)
	}
	if !cfg.ReadOnly {
		t.Fatal("read-only must be enabled by default")
	}
}

// TestNormalizeAllowOps 覆盖 --allow-ops 的默认值、类别解析与非法值。
func TestNormalizeAllowOps(t *testing.T) {
	t.Run("default read-only", func(t *testing.T) {
		cfg, err := Normalize(validSQLiteOptions())
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		if !cfg.ReadOnly || len(cfg.AllowOps) != 0 {
			t.Fatalf("expected read-only by default, got ReadOnly=%v AllowOps=%v", cfg.ReadOnly, cfg.AllowOps)
		}
	})

	t.Run("dml enables writes", func(t *testing.T) {
		opts := validSQLiteOptions()
		opts.AllowOps = " DML , dml "
		cfg, err := Normalize(opts)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		if cfg.ReadOnly {
			t.Fatal("ReadOnly should be false when dml is allowed")
		}
		if len(cfg.AllowOps) != 1 || cfg.AllowOps[0] != "dml" {
			t.Fatalf("AllowOps = %v, want [dml]", cfg.AllowOps)
		}
	})

	t.Run("dql only keeps sql read-only", func(t *testing.T) {
		opts := validSQLiteOptions()
		opts.AllowOps = "dql"
		cfg, err := Normalize(opts)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		if !cfg.ReadOnly {
			t.Fatal("SQL session must stay read-only when only dql is allowed")
		}
	})

	t.Run("dcl disables session read-only", func(t *testing.T) {
		opts := validSQLiteOptions()
		opts.AllowOps = "dcl"
		cfg, err := Normalize(opts)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		if cfg.ReadOnly {
			t.Fatal("ReadOnly should be false when dcl is allowed")
		}
	})

	t.Run("redis is always writable", func(t *testing.T) {
		opts := validSQLiteOptions()
		opts.Type = "redis"
		opts.Database = ""
		opts.Host = "127.0.0.1"
		cfg, err := Normalize(opts)
		if err != nil {
			t.Fatalf("Normalize: %v", err)
		}
		if cfg.ReadOnly {
			t.Fatal("redis must not be session read-only")
		}
	})

	t.Run("redis no longer a valid class", func(t *testing.T) {
		opts := validSQLiteOptions()
		opts.AllowOps = "redis"
		if _, err := Normalize(opts); err == nil || !strings.Contains(err.Error(), "--allow-ops") {
			t.Fatalf("expected --allow-ops error for redis, got %v", err)
		}
	})

	t.Run("invalid value", func(t *testing.T) {
		opts := validSQLiteOptions()
		opts.AllowOps = "dml,drop"
		if _, err := Normalize(opts); err == nil || !strings.Contains(err.Error(), "--allow-ops") {
			t.Fatalf("expected --allow-ops error, got %v", err)
		}
	})

	t.Run("empty entry", func(t *testing.T) {
		opts := validSQLiteOptions()
		opts.AllowOps = "dml,,ddl"
		if _, err := Normalize(opts); err == nil || !strings.Contains(err.Error(), "empty") {
			t.Fatalf("expected empty value error, got %v", err)
		}
	})
}

func TestNormalizeSQLiteRequiresDatabase(t *testing.T) {
	opts := validSQLiteOptions()
	opts.Database = "   "
	if _, err := Normalize(opts); err == nil {
		t.Fatal("expected error when --database is missing for sqlite")
	}
}

func TestNormalizeSQLAliasConflict(t *testing.T) {
	opts := validSQLiteOptions()
	opts.SQL = "select 2"
	opts.SQLSet = true
	if _, err := Normalize(opts); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("expected mutual exclusion error, got %v", err)
	}
}

// 表驱动测试（table-driven test）是 Go 的常见写法：
// 把用例写进切片，再循环执行，便于增删用例。
func TestNormalizeValidationErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Options)
		want   string
	}{
		{"bad type", func(o *Options) { o.Type = "oracle" }, "unsupported --type"},
		{"empty type", func(o *Options) { o.Type = "" }, "--type is required"},
		{"bad format", func(o *Options) { o.Format = "yaml" }, "unsupported --format"},
		{"max rows", func(o *Options) { o.MaxRows = 0 }, "--max-rows"},
		{"max rows limit", func(o *Options) { o.MaxRows = MaxRowsLimit + 1 }, "--max-rows"},
		{"timeout", func(o *Options) { o.Timeout = 0 }, "--timeout"},
		{"timeout limit", func(o *Options) { o.Timeout = TimeoutLimit + 1 }, "--timeout"},
		{"negative db", func(o *Options) { o.DB = -1 }, "--db"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := validSQLiteOptions()
			tc.mutate(&opts)
			_, err := Normalize(opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestNormalizeNonSQLiteRequiresHost(t *testing.T) {
	opts := Options{
		Type:     "mysql",
		Query:    "select 1",
		QuerySet: true,
		Format:   "json",
		MaxRows:  1000,
		Timeout:  30,
	}
	if _, err := Normalize(opts); err == nil || !strings.Contains(err.Error(), "--host is required") {
		t.Fatalf("expected --host error, got %v", err)
	}
}

// 循环验证各类型的默认端口；闭包/迭代变量在 Go 1.22+ 每轮都是新变量。
func TestNormalizePortDefaults(t *testing.T) {
	cases := []struct {
		typ  string
		want int
	}{
		{"mysql", 3306},
		{"pgsql", 5432},
		{"postgres", 5432},
		{"redis", 6379},
	}
	for _, tc := range cases {
		opts := Options{
			Type:     tc.typ,
			Host:     "127.0.0.1",
			Query:    "select 1",
			QuerySet: true,
			Format:   "json",
			MaxRows:  1000,
			Timeout:  30,
		}
		cfg, err := Normalize(opts)
		if err != nil {
			t.Fatalf("%s: Normalize: %v", tc.typ, err)
		}
		if cfg.Port != tc.want {
			t.Fatalf("%s: port = %d, want %d", tc.typ, cfg.Port, tc.want)
		}
	}
}
