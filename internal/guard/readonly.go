package guard

import (
	"fmt"
	"strings"
	"unicode"
)

// Check validates a query against the read-only whitelist for the given type.
func Check(typ, query string) error {
	if typ == "redis" {
		return checkRedis(query)
	}
	return checkSQL(query)
}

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
}

func checkSQL(query string) error {
	s := stripLeadingComments(query)
	if s == "" {
		return fmt.Errorf("empty query is not allowed in read-only mode")
	}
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
	if first == "WITH" {
		for _, w := range words(strings.ToUpper(body)) {
			if sqlWriteWords[w] {
				return fmt.Errorf("WITH query contains write operation %s, denied in read-only mode", w)
			}
		}
	}
	return nil
}

// stripLeadingComments removes leading whitespace, "--" line comments and
// "/* */" block comments.
func stripLeadingComments(s string) string {
	for {
		t := strings.TrimLeft(s, " \t\r\n")
		if strings.HasPrefix(t, "--") {
			if i := strings.IndexByte(t, '\n'); i >= 0 {
				s = t[i+1:]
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

func firstKeyword(s string) string {
	for i, r := range s {
		if !unicode.IsLetter(r) {
			return strings.ToUpper(strings.TrimSpace(s[:i]))
		}
	}
	return strings.ToUpper(strings.TrimSpace(s))
}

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
	"KEYS":          true,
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
	fields := strings.Fields(strings.TrimSpace(query))
	if len(fields) == 0 {
		return fmt.Errorf("empty command is not allowed in read-only mode")
	}
	cmd := strings.ToUpper(strings.Trim(fields[0], `"'`))
	if !redisReadOnly[cmd] {
		return fmt.Errorf("Redis command %s is not allowed in read-only mode", cmd)
	}
	return nil
}
