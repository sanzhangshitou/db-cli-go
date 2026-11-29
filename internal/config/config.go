package config

import (
	"fmt"
	"strings"
)

// Limits keep a single CLI call from returning huge payloads or running for
// too long.
const (
	DefaultMaxRows = 1000
	MaxRowsLimit   = 10000
	DefaultTimeout = 30
	TimeoutLimit   = 300
)

// Config is the normalized configuration used by drivers.
type Config struct {
	Type     string
	Host     string
	Port     int
	User     string
	Password string
	Database string
	DB       int
	Query    string
	Format   string
	MaxRows  int
	Timeout  int
	ReadOnly bool
}

// Options is the raw flag input. The *Set fields record whether the flag was
// explicitly provided, because defaults (port/user/query alias) depend on it.
// Read-only is intentionally not an option: it is always enforced.
type Options struct {
	Type     string
	Host     string
	Port     int
	PortSet  bool
	User     string
	Password string
	Database string
	DB       int
	Query    string
	QuerySet bool
	SQL      string
	SQLSet   bool
	Format   string
	MaxRows  int
	Timeout  int
}

// Normalize validates raw options, applies type-dependent defaults and returns
// the normalized Config. All returned errors are argument errors (INVALID_ARGS).
func Normalize(o Options) (*Config, error) {
	typ := strings.ToLower(strings.TrimSpace(o.Type))
	switch typ {
	case "mysql", "pgsql", "redis", "sqlite":
	case "postgres", "postgresql":
		typ = "pgsql"
	case "":
		return nil, fmt.Errorf("--type is required (mysql, pgsql, redis or sqlite)")
	default:
		return nil, fmt.Errorf("unsupported --type %q (want mysql, pgsql, redis or sqlite)", o.Type)
	}

	host := strings.TrimSpace(o.Host)
	if typ != "sqlite" && host == "" {
		return nil, fmt.Errorf("--host is required")
	}
	if typ == "sqlite" && strings.TrimSpace(o.Database) == "" {
		return nil, fmt.Errorf("--database is required for sqlite (path to the database file)")
	}

	if o.QuerySet && o.SQLSet {
		return nil, fmt.Errorf("--sql and --query are mutually exclusive")
	}
	query := o.Query
	if o.SQLSet {
		query = o.SQL
	}
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("--query (or --sql) is required")
	}

	port := o.Port
	if typ == "sqlite" {
		// SQLite is file-based; host/port/user/pwd are not used.
		port = 0
	} else {
		if !o.PortSet {
			switch typ {
			case "mysql":
				port = 3306
			case "pgsql":
				port = 5432
			case "redis":
				port = 6379
			}
		}
		if port < 1 || port > 65535 {
			return nil, fmt.Errorf("--port must be between 1 and 65535, got %d", port)
		}
	}

	// Redis defaults to the "default" ACL user; it is only sent on the wire
	// when a password is provided (see driver.Open).
	user := o.User
	if typ == "redis" && user == "" {
		user = "default"
	}

	if o.DB < 0 {
		return nil, fmt.Errorf("--db must be non-negative, got %d", o.DB)
	}

	format := strings.ToLower(strings.TrimSpace(o.Format))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "table" {
		return nil, fmt.Errorf("unsupported --format %q (want json or table)", o.Format)
	}

	if o.MaxRows < 1 || o.MaxRows > MaxRowsLimit {
		return nil, fmt.Errorf("--max-rows must be between 1 and %d, got %d", MaxRowsLimit, o.MaxRows)
	}
	if o.Timeout < 1 || o.Timeout > TimeoutLimit {
		return nil, fmt.Errorf("--timeout must be between 1 and %d seconds, got %d", TimeoutLimit, o.Timeout)
	}

	return &Config{
		Type:     typ,
		Host:     host,
		Port:     port,
		User:     user,
		Password: o.Password,
		Database: o.Database,
		DB:       o.DB,
		Query:    query,
		Format:   format,
		MaxRows:  o.MaxRows,
		Timeout:  o.Timeout,
		// dbcli never allows data modification; drivers also enforce this at
		// the session level where the backend supports it.
		ReadOnly: true,
	}, nil
}
