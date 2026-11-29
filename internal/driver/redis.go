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

// Redis 实现 Driver 接口。
type Redis struct {
	client *redis.Client
}

// silentLogger 实现 go-redis 的日志接口，但什么都不输出。
//
// 接口方法变参写 `...interface{}`，调用方可以传任意数量参数。
type silentLogger struct{}

func (silentLogger) Printf(context.Context, string, ...interface{}) {}

// init 函数在包被导入时自动执行，用来全局替换 go-redis 的日志器，
// 避免连接池警告打印到 stderr 干扰 Agent。
func init() {
	redis.SetLogger(silentLogger{})
}

func (d *Redis) Open(ctx context.Context, cfg config.Config) error {
	opts := &redis.Options{
		Addr: net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		DB:   cfg.DB,
		// 固定 RESP2：返回结构更稳定，数组结果也更容易按行数截断。
		Protocol:     2,
		DialTimeout:  time.Duration(cfg.Timeout) * time.Second,
		ReadTimeout:  time.Duration(cfg.Timeout) * time.Second,
		WriteTimeout: time.Duration(cfg.Timeout) * time.Second,
	}

	// 只有提供密码时才发送用户名，避免无认证服务器收到 AUTH 报错。
	if cfg.Password != "" {
		opts.Password = cfg.Password
		if cfg.User != "" {
			opts.Username = cfg.User
		}
	}

	client := redis.NewClient(opts)

	// Ping 失败或 panic 时关闭客户端。
	ready := false
	defer func() {
		if !ready {
			_ = client.Close()
		}
	}()

	// Ping 实际建立连接并检查认证。
	if err := client.Ping(ctx).Err(); err != nil {
		return classifyRedis(err, "open")
	}

	d.client = client
	ready = true
	return nil
}

// Exec 的命名返回值用于 defer recover 修改。
func (d *Redis) Exec(ctx context.Context, query string, maxRows int) (res *Result, err error) {
	// panic 保护。
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, panicError(r)
		}
	}()

	// 把 "HGETALL user:1" 解析为参数切片。
	args, err := splitCommand(query)
	if err != nil {
		return nil, New(CodeQuerySyntax, err.Error(), `--query 示例: "HGETALL user:1"`)
	}

	// Do 是变参函数：Do(ctx, arg1, arg2, ...)。
	// 但 args 是 []string，而 Do 需要 []any，所以先逐项转换。
	doArgs := make([]any, len(args))
	for i, a := range args {
		doArgs[i] = a
	}

	// ... 展开切片，效果等价于一个个传参。
	cmd := d.client.Do(ctx, doArgs...)

	// redis.Nil 表示“key 不存在”，这是正常结果，不是错误。
	if err := cmd.Err(); err != nil && !errors.Is(err, redis.Nil) {
		return nil, classifyRedis(err, "exec")
	}

	val, _ := cmd.Result()
	isHashGet := strings.EqualFold(args[0], "HGETALL")

	// 数组结果按行数截断；HGETALL 以 field/value 对计数。
	val, truncated := capRedisReply(val, isHashGet, maxRows)
	if isHashGet {
		val = hashToMap(val)
	}

	return &Result{Raw: normalizeRedisValue(val), Truncated: truncated}, nil
}

// capRedisReply 限制数组结果长度。
//
// `v.([]any)` 是类型断言：判断动态值是不是 []any，成功时 ok 为 true。
func capRedisReply(v any, hashGet bool, maxRows int) (any, bool) {
	arr, ok := v.([]any)
	if !ok || maxRows <= 0 {
		return v, false
	}

	limit := maxRows
	if hashGet {
		// 每两个元素是一对 field/value。
		if maxRows > len(arr)/2 {
			return v, false
		}
		limit = maxRows * 2
	}
	if len(arr) <= limit {
		return v, false
	}

	// 切片 arr[:limit] 与原切片共享底层数组，不会复制元素。
	return arr[:limit], true
}

func (d *Redis) Close() error {
	if d.client != nil {
		return d.client.Close()
	}
	return nil
}

// splitCommand 把 Redis 命令字符串拆成参数，支持单/双引号与反斜杠转义。
func splitCommand(s string) ([]string, error) {
	var (
		args    []string
		cur     strings.Builder // 高效拼接字符串
		inToken bool            // 当前是否正在累积一个参数
		quote   rune            // 0 表示不在引号内
		escaped bool
	)

	// 闭包：把当前累积的内容推入 args。
	flush := func() {
		if inToken {
			args = append(args, cur.String())
			cur.Reset()
			inToken = false
		}
	}

	// range 字符串会按 rune（Unicode 码点）遍历，而不是按字节。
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

// hashToMap 把 RESP2 HGETALL 的平铺数组 [k1,v1,k2,v2] 转成 map。
func hashToMap(v any) any {
	arr, ok := v.([]any)
	if !ok {
		return v
	}
	m := make(map[string]any, len(arr)/2)
	for i := 0; i+1 < len(arr); i += 2 {
		// fmt.Sprint 把任意值转成字符串，用作 map 的 key。
		m[fmt.Sprint(arr[i])] = arr[i+1]
	}
	return m
}

// normalizeRedisValue 递归把 Redis 返回的异构类型转成 JSON 可序列化的结构。
//
// `switch t := v.(type)` 根据动态类型分支；map[any]any 的 key 不能直接序列化，
// 所以统一转成 map[string]any。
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

// classifyRedis 根据错误文本归类。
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
