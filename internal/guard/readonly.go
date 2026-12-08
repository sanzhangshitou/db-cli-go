// Package guard 实现 SQL 操作分类校验；Redis 仅校验命令非空。
//
// 这里都是纯函数：输入字符串，输出 error；不涉及网络和数据库。
package guard

import (
	"fmt"
	"strings"
	"unicode"
)

// Check 根据数据库类型选择校验规则，等价于未传 --allow-ops（严格只读）。
func Check(typ, query string) error {
	return CheckWithOps(typ, query, nil)
}

// CheckWithOps 按 --allow-ops 放开指定类别的 SQL 操作。
//
// typ 为数据库类型；query 为待执行的 SQL 或 Redis 命令；
// allowOps 取值 dql/dml/ddl/dcl/tcl/utility/all，为空时 SQL 严格只读。
// Redis 不参与分类：所有非空命令默认放行，allowOps 对其无效。
// 返回 nil 表示允许执行；返回 error 表示拒绝，错误信息中包含放行方式。
//
// @author 张磊
func CheckWithOps(typ, query string, allowOps []string) error {
	if typ == "redis" {
		return checkRedis(query)
	}
	return checkSQL(query, allowedOpSet(allowOps))
}

// allOpCategories 是 all 展开后的全部类别。
var allOpCategories = []string{"dql", "dml", "ddl", "dcl", "tcl", "utility"}

// allowedOpSet 把 --allow-ops 列表展开成集合；all 等价于全部类别。
//
// @author 张磊
func allowedOpSet(allowOps []string) map[string]bool {
	set := make(map[string]bool, len(allowOps)+len(allOpCategories))
	for _, op := range allowOps {
		set[op] = true
	}
	if set["all"] {
		for _, op := range allOpCategories {
			set[op] = true
		}
	}
	return set
}

// sqlCategory 把 SQL 首关键字映射到操作类别：
//
//	dql：查询（SELECT/VALUES/TABLE/SHOW/DESCRIBE/EXPLAIN/WITH）
//	dml：数据变更（INSERT/UPDATE/DELETE/MERGE/REPLACE/COPY）
//	ddl：结构定义（CREATE/ALTER/DROP/TRUNCATE/RENAME/COMMENT/ATTACH/DETACH/REFRESH）
//	dcl：权限控制（GRANT/REVOKE）
//	tcl：事务与锁控制（BEGIN/START/COMMIT/ROLLBACK/SAVEPOINT/RELEASE/LOCK/UNLOCK）
//	utility：会话、维护、过程调用等管理类（SET/USE/CALL/EXECUTE/VACUUM/ANALYZE/...）
var sqlCategory = map[string]string{
	// DQL
	"SELECT":   "dql",
	"VALUES":   "dql",
	"TABLE":    "dql",
	"SHOW":     "dql",
	"DESCRIBE": "dql",
	"DESC":     "dql",
	"EXPLAIN":  "dql",
	"WITH":     "dql",
	// DML
	"INSERT":  "dml",
	"UPDATE":  "dml",
	"DELETE":  "dml",
	"MERGE":   "dml",
	"REPLACE": "dml",
	"COPY":    "dml",
	// DDL
	"CREATE":   "ddl",
	"ALTER":    "ddl",
	"DROP":     "ddl",
	"TRUNCATE": "ddl",
	"RENAME":   "ddl",
	"COMMENT":  "ddl",
	"ATTACH":   "ddl",
	"DETACH":   "ddl",
	"REFRESH":  "ddl",
	"SECURITY": "ddl",
	// DCL
	"GRANT":  "dcl",
	"REVOKE": "dcl",
	// TCL
	"BEGIN":     "tcl",
	"START":     "tcl",
	"COMMIT":    "tcl",
	"ROLLBACK":  "tcl",
	"SAVEPOINT": "tcl",
	"RELEASE":   "tcl",
	"LOCK":      "tcl",
	"UNLOCK":    "tcl",
	"DECLARE":   "tcl",
	// Utility
	"SET":        "utility",
	"USE":        "utility",
	"CALL":       "utility",
	"EXECUTE":    "utility",
	"EXEC":       "utility",
	"DO":         "utility",
	"VACUUM":     "utility",
	"ANALYZE":    "utility",
	"REINDEX":    "utility",
	"PRAGMA":     "utility",
	"PREPARE":    "utility",
	"DEALLOCATE": "utility",
	"DISCARD":    "utility",
	"LISTEN":     "utility",
	"NOTIFY":     "utility",
	"UNLISTEN":   "utility",
	"LOAD":       "utility",
	"CLUSTER":    "utility",
	"CHECKPOINT": "utility",
	"KILL":       "utility",
	"FLUSH":      "utility",
	"RESET":      "utility",
	"SHUTDOWN":   "utility",
	"INSTALL":    "utility",
	"UNINSTALL":  "utility",
	"REASSIGN":   "utility",
	"FETCH":      "utility",
	"MOVE":       "utility",
	"CLOSE":      "utility",
}

// isWriteCategory 判断类别是否需要在 --allow-ops 中显式放行（dql 默认允许）。
func isWriteCategory(cat string) bool {
	switch cat {
	case "dml", "ddl", "dcl", "tcl", "utility":
		return true
	}
	return false
}

func checkSQL(query string, allowed map[string]bool) error {
	s := stripLeadingComments(query)
	body := strings.TrimSpace(s)
	if body == "" {
		return fmt.Errorf("empty query is not allowed")
	}

	// 放开任何非查询类别时允许语句末尾带一个分号，但仍拒绝多语句。
	writeMode := allowed["dml"] || allowed["ddl"] || allowed["dcl"] || allowed["tcl"] || allowed["utility"]
	if writeMode {
		body = strings.TrimSpace(strings.TrimSuffix(body, ";"))
	}
	if strings.Contains(body, ";") {
		return fmt.Errorf("multiple statements are not allowed")
	}

	first := firstKeyword(body)
	if first == "" {
		return fmt.Errorf("unable to determine statement type")
	}

	// 切成大写单词，用于检查语句体里有没有写操作。
	toks := words(strings.ToUpper(body))
	cat := sqlCategory[first]
	// SET TRANSACTION 归入 TCL；其余 SET 归入 utility。
	if first == "SET" && len(toks) > 1 && toks[1] == "TRANSACTION" {
		cat = "tcl"
	}

	if cat == "dql" {
		return checkReadQuery(first, toks, allowed)
	}
	if cat == "" {
		if allowed["all"] {
			return nil
		}
		return fmt.Errorf("statement %s is not allowed (default is read-only; pass --allow-ops all if you really need it)", first)
	}
	if allowed["all"] || allowed[cat] {
		return nil
	}
	return fmt.Errorf("statement %s (%s) is not allowed (default is read-only; pass --allow-ops %s to allow it)", first, cat, cat)
}

// explainOptions 是 EXPLAIN 的选项词，扫描语句体前需要跳过，避免把 ANALYZE 误判为 utility 操作。
var explainOptions = map[string]bool{
	"ANALYZE": true, "VERBOSE": true, "COSTS": true, "BUFFERS": true,
	"TIMING": true, "SUMMARY": true, "SETTINGS": true, "WAL": true,
	"FORMAT": true, "TRUE": true, "FALSE": true, "ON": true, "OFF": true,
	"JSON": true, "TEXT": true, "XML": true, "YAML": true,
}

// checkReadQuery 校验 DQL 语句：默认允许，但拦截其中的写操作与危险导出。
func checkReadQuery(first string, toks []string, allowed map[string]bool) error {
	// WITH / EXPLAIN 的语句体可能真正执行写入，必须扫描语句体。
	// EXPLAIN 的选项（ANALYZE/VERBOSE/BUFFERS 等）不是操作，跳过它们再从真正的语句开始扫描。
	if first == "WITH" || first == "EXPLAIN" {
		start := 0
		if first == "EXPLAIN" {
			start = 1
			for start < len(toks) && explainOptions[toks[start]] {
				start++
			}
		}
		for _, w := range toks[start:] {
			wcat := sqlCategory[w]
			if isWriteCategory(wcat) && !allowed[wcat] && !allowed["all"] {
				return fmt.Errorf("%s query contains %s operation %s; pass --allow-ops %s to allow it (default is read-only)", first, wcat, w, wcat)
			}
		}
	}
	if first == "SELECT" && hasLockingClause(toks) && !allowed["dml"] && !allowed["all"] {
		return fmt.Errorf("locking reads (FOR UPDATE / FOR SHARE / LOCK IN SHARE MODE) require --allow-ops dml")
	}
	// seq... 是可变参数：可以传任意多个字符串。
	if hasSequence(toks, "INTO", "OUTFILE") || hasSequence(toks, "INTO", "DUMPFILE") {
		return fmt.Errorf("SELECT INTO file is not allowed")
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

// checkRedis 只校验命令非空；Redis 不参与 SQL 操作分类，所有命令默认放行。
//
// @author 张磊
func checkRedis(query string) error {
	if len(strings.Fields(strings.TrimSpace(query))) == 0 {
		return fmt.Errorf("empty command is not allowed")
	}
	return nil
}
