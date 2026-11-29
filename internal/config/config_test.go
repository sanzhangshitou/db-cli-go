package config

import (
	"strings"
	"testing"
)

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
		t.Fatal("read-only must always be enabled")
	}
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
