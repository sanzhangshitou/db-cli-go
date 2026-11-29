package driver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/redis/go-redis/v9"

	"dbcli/internal/config"
)

// Redis implements Driver for Redis.
type Redis struct {
	client *redis.Client
}

// silentLogger keeps go-redis from writing pool warnings to stderr; errors are
// reported through the structured envelope instead.
type silentLogger struct{}

func (silentLogger) Printf(context.Context, string, ...interface{}) {}

func init() {
	redis.SetLogger(silentLogger{})
}

func (d *Redis) Open(ctx context.Context, cfg config.Config) error {
	opts := &redis.Options{
		Addr:         net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		DB:           cfg.DB,
		Protocol:     2, // flat RESP2 arrays are easy to cap deterministically
		DialTimeout:  time.Duration(cfg.Timeout) * time.Second,
		ReadTimeout:  time.Duration(cfg.Timeout) * time.Second,
		WriteTimeout: time.Duration(cfg.Timeout) * time.Second,
	}
	// Send AUTH only when a password exists; otherwise a username alone would
	// trigger an AUTH command against servers without auth configured.
	if cfg.Password != "" {
		opts.Password = cfg.Password
		if cfg.User != "" {
			opts.Username = cfg.User
		}
	}

	client := redis.NewClient(opts)
	// Close the client if the connectivity check fails or panics.
	ready := false
	defer func() {
		if !ready {
			_ = client.Close()
		}
	}()
	if err := client.Ping(ctx).Err(); err != nil {
		return classifyRedis(err, "open")
	}
	d.client = client
	ready = true
	return nil
}

func (d *Redis) Exec(ctx context.Context, query string, maxRows int) (res *Result, err error) {
	// Convert driver panics into structured errors.
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, panicError(r)
		}
	}()

	args, err := splitCommand(query)
	if err != nil {
		return nil, New(CodeQuerySyntax, err.Error(), `--query 示例: "HGETALL user:1"`)
	}

	doArgs := make([]any, len(args))
	for i, a := range args {
		doArgs[i] = a
	}
	cmd := d.client.Do(ctx, doArgs...)
	if err := cmd.Err(); err != nil && !errors.Is(err, redis.Nil) {
		return nil, classifyRedis(err, "exec")
	}
	val, _ := cmd.Result()
	isHashGet := strings.EqualFold(args[0], "HGETALL")
	val, truncated := capRedisReply(val, isHashGet, maxRows)
	if isHashGet {
		val = hashToMap(val)
	}
	return &Result{Raw: normalizeRedisValue(val), Truncated: truncated}, nil
}

// capRedisReply limits array replies so one command cannot flood the agent
// context. HGETALL returns field/value pairs, so maxRows counts pairs.
func capRedisReply(v any, hashGet bool, maxRows int) (any, bool) {
	arr, ok := v.([]any)
	if !ok || maxRows <= 0 {
		return v, false
	}
	limit := maxRows
	if hashGet {
		if maxRows > len(arr)/2 {
			return v, false
		}
		limit = maxRows * 2
	}
	if len(arr) <= limit {
		return v, false
	}
	return arr[:limit], true
}

func (d *Redis) Close() error {
	if d.client != nil {
		return d.client.Close()
	}
	return nil
}

// splitCommand splits a Redis command string, honoring single/double quotes and
// backslash escapes.
func splitCommand(s string) ([]string, error) {
	var (
		args    []string
		cur     strings.Builder
		inToken bool
		quote   rune
		escaped bool
	)
	flush := func() {
		if inToken {
			args = append(args, cur.String())
			cur.Reset()
			inToken = false
		}
	}

	for _, r := range s {
		switch {
		case escaped:
			switch r {
			case 'n':
				cur.WriteByte('\n')
			case 'r':
				cur.WriteByte('\r')
			case 't':
				cur.WriteByte('\t')
			default:
				cur.WriteRune(r)
			}
			escaped = false
			inToken = true
		case quote != 0:
			switch r {
			case '\\':
				escaped = true
			case quote:
				quote = 0
			default:
				cur.WriteRune(r)
			}
		case r == '\\':
			escaped = true
			inToken = true
		case r == '"' || r == '\'':
			quote = r
			inToken = true
		case unicode.IsSpace(r):
			flush()
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if escaped {
		cur.WriteByte('\\')
		inToken = true
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated quote in command")
	}
	flush()
	if len(args) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	return args, nil
}

// hashToMap converts a flat RESP2 HGETALL reply ([k1, v1, k2, v2]) into a map.
func hashToMap(v any) any {
	arr, ok := v.([]any)
	if !ok {
		return v
	}
	m := make(map[string]any, len(arr)/2)
	for i := 0; i+1 < len(arr); i += 2 {
		m[fmt.Sprint(arr[i])] = arr[i+1]
	}
	return m
}

// normalizeRedisValue makes heterogeneous Redis replies JSON-safe.
func normalizeRedisValue(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case []byte:
		return string(t)
	case map[string]string:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[k] = normalizeRedisValue(val)
		}
		return m
	case map[any]any:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[fmt.Sprint(k)] = normalizeRedisValue(val)
		}
		return m
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[k] = normalizeRedisValue(val)
		}
		return m
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = normalizeRedisValue(val)
		}
		return out
	case []string:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = val
		}
		return out
	default:
		return v
	}
}

func classifyRedis(err error, stage string) *CLIError {
	msg := err.Error()
	upper := strings.ToUpper(msg)

	if strings.Contains(upper, "WRONGPASS") ||
		strings.Contains(upper, "NOAUTH") ||
		strings.Contains(upper, "INVALID PASSWORD") ||
		strings.Contains(upper, "CLIENT SENT AUTH") {
		return New(CodeAuthFailed, msg, "检查 --pwd（Redis 6+ 还需检查 --user ACL）")
	}

	if strings.Contains(upper, "UNKNOWN COMMAND") ||
		strings.HasPrefix(upper, "ERR") ||
		strings.HasPrefix(upper, "WRONGTYPE") {
		return New(CodeQuerySyntax, msg, "检查 --query 的 Redis 命令与参数")
	}

	return classifyNet(err, stage)
}
