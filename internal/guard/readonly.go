// Package guard 实现 SQL / Redis 的只读白名单校验。
//
// 这里都是纯函数：输入字符串，输出 error；不涉及网络和数据库。
package guard

import (
	"fmt"
	"strings"
	"unicode"
)

// Check 根据数据库类型选择校验规则。
func Check(typ, query string) error {
	if typ == "redis" {
		return checkRedis(query)
	}
	return checkSQL(query)
}

// Go 没有 Set 类型，通常用 map[T]bool 模拟集合：
// 判断 key 是否存在时写 sqlAllowed[first]，值为 true 表示允许。
var sqlAllowed = map[string]bool{
	"SELECT":   true,
	"SHOW":     true,
	"DESCRIBE": true,
	"DESC":     true,
	"EXPLAIN":  true,
	"WITH":     true,
}

var sqlWriteWords = map[string]bool{
	"INSERT":   true,
	"UPDATE":   true,
	"DELETE":   true,
	"MERGE":    true,
	"REPLACE":  true,
	"CREATE":   true,
	"DROP":     true,
	"ALTER":    true,
	"TRUNCATE": true,
	"GRANT":    true,
	"REVOKE":   true,
	"CALL":     true,
	"SET":      true,
	"LOCK":     true,
	"COPY":     true,
	"VACUUM":   true,
	"REINDEX":  true,
	"ATTACH":   true,
	"DETACH":   true,
	"EXECUTE":  true,
	"EXEC":     true,
}

func checkSQL(query string) error {
	s := stripLeadingComments(query)
	if s == "" {
		return fmt.Errorf("empty query is not allowed in read-only mode")
	}

	// 只读模式下拒绝任何分号，避免多语句。
	body := strings.TrimSpace(s)
	if strings.Contains(body, ";") {
		return fmt.Errorf("multiple statements are not allowed in read-only mode")
	}

	first := firstKeyword(body)
	if first == "" {
		return fmt.Errorf("unable to determine statement type in read-only mode")
	}
	if !sqlAllowed[first] {
		return fmt.Errorf("statement %s is not allowed in read-only mode (allowed: SELECT, SHOW, DESCRIBE, EXPLAIN, WITH)", first)
	}

	// 切成大写单词，用于检查语句体里有没有写操作。
	toks := words(strings.ToUpper(body))
	switch first {
	case "WITH", "EXPLAIN":
		// EXPLAIN ANALYZE / CTE 内部可能真正执行写入，必须扫描整个语句体。
		for _, w := range toks {
			if sqlWriteWords[w] {
				return fmt.Errorf("%s query contains write operation %s, denied in read-only mode", first, w)
			}
		}
	case "SELECT":
		if hasLockingClause(toks) {
			return fmt.Errorf("locking reads (FOR UPDATE / FOR SHARE / LOCK IN SHARE MODE) are not allowed in read-only mode")
		}
		// seq... 是可变参数：可以传任意多个字符串。
		if hasSequence(toks, "INTO", "OUTFILE") || hasSequence(toks, "INTO", "DUMPFILE") {
			return fmt.Errorf("SELECT INTO file is not allowed in read-only mode")
		}
	}
	return nil
}

func hasLockingClause(toks []string) bool {
	for i, w := range toks {
		if w == "LOCK" {
			return true
		}
		if w == "FOR" {
			// 往后看最多 3 个单词，覆盖 FOR UPDATE / FOR NO KEY UPDATE / FOR SHARE。
			for j := i + 1; j < len(toks) && j <= i+3; j++ {
				if toks[j] == "UPDATE" || toks[j] == "SHARE" {
					return true
				}
			}
		}
	}
	return false
}

// hasSequence 判断 toks 中是否出现连续子序列 seq。
func hasSequence(toks []string, seq ...string) bool {
	if len(seq) == 0 || len(toks) < len(seq) {
		return false
	}
	for i := 0; i+len(seq) <= len(toks); i++ {
		match := true
		for j, s := range seq {
			// toks[i+j] 依赖下标运算，go vet 会检查越界风险。
			if toks[i+j] != s {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// stripLeadingComments 去掉开头的空白、"--" 行注释和 "/* */" 块注释。
func stripLeadingComments(s string) string {
	for {
		t := strings.TrimLeft(s, " \t\r\n")
		if strings.HasPrefix(t, "--") {
			// IndexByte 找换行符；i >= 0 表示找到了。
			if i := strings.IndexByte(t, '\n'); i >= 0 {
				s = t[i+1:] // 字符串切片：跳过这一行
				continue
			}
			return ""
		}
		if strings.HasPrefix(t, "/*") {
			if i := strings.Index(t, "*/"); i >= 0 {
				s = t[i+2:]
				continue
			}
			return ""
		}
		return t
	}
}

// firstKeyword 取开头连续的字母（Unicode 字母）作为关键字。
func firstKeyword(s string) string {
	// range 字符串时，i 是字节下标，r 是当前字符（rune）。
	for i, r := range s {
		if !unicode.IsLetter(r) {
			return strings.ToUpper(strings.TrimSpace(s[:i]))
		}
	}
	return strings.ToUpper(strings.TrimSpace(s))
}

// words 按“非字母/数字/下划线”切词。
// FieldsFunc 接收一个判断分隔符的函数，返回切片。
func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
}

var redisReadOnly = map[string]bool{
	"GET":           true,
	"MGET":          true,
	"STRLEN":        true,
	"GETRANGE":      true,
	"EXISTS":        true,
	"TYPE":          true,
	"TTL":           true,
	"PTTL":          true,
	"SCAN":          true,
	"RANDOMKEY":     true,
	"DBSIZE":        true,
	"PING":          true,
	"ECHO":          true,
	"INFO":          true,
	"TIME":          true,
	"MEMORY":        true,
	"HGET":          true,
	"HMGET":         true,
	"HGETALL":       true,
	"HKEYS":         true,
	"HVALS":         true,
	"HLEN":          true,
	"HEXISTS":       true,
	"HSCAN":         true,
	"LLEN":          true,
	"LRANGE":        true,
	"LINDEX":        true,
	"SMEMBERS":      true,
	"SISMEMBER":     true,
	"SCARD":         true,
	"SSCAN":         true,
	"ZRANGE":        true,
	"ZREVRANGE":     true,
	"ZRANGEBYSCORE": true,
	"ZSCORE":        true,
	"ZCARD":         true,
	"ZCOUNT":        true,
	"ZSCAN":         true,
	"XLEN":          true,
	"XRANGE":        true,
	"XREVRANGE":     true,
}

func checkRedis(query string) error {
	// Fields 按任意空白拆分字符串。
	fields := strings.Fields(strings.TrimSpace(query))
	if len(fields) == 0 {
		return fmt.Errorf("empty command is not allowed in read-only mode")
	}
	// Trim 去掉命令名两端可能带的引号，再统一大写。
	cmd := strings.ToUpper(strings.Trim(fields[0], `"'`))
	if !redisReadOnly[cmd] {
		return fmt.Errorf("Redis command %s is not allowed in read-only mode", cmd)
	}
	return nil
}
