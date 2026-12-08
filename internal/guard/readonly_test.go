package guard

import "testing"

// 同时断言“该放行的能放行”和“该拒绝的能拒绝”。
// t.Errorf 只记录失败并继续执行，适合一次检查多组用例。
func TestCheckSQLiteReadOnly(t *testing.T) {
	allowed := []string{
		"select 1",
		"  SELECT id, name FROM t WHERE id = 1",
		"select * from t where name = 'update'",
		"show tables",
		"describe t",
		"desc t",
		"explain select 1",
		"with x as (select 1) select * from x",
		"-- leading comment\nselect 1",
		"/* block comment */ select 1",
	}
	for _, q := range allowed {
		if err := Check("sqlite", q); err != nil {
			t.Errorf("query %q should be allowed, got: %v", q, err)
		}
	}

	denied := []string{
		"insert into t values (1)",
		"update t set name = 'x'",
		"delete from t",
		"drop table t",
		"create table t(id int)",
		"pragma journal_mode = wal",
		"set a = 1",
		"select 1; select 2",
		"select 1;",
		"with x as (select 1) insert into t select * from x",
		"explain analyze delete from t",
		"select * from t for update",
		"select * from t for share",
		"select * from t lock in share mode",
		"select * into outfile '/tmp/x' from t",
		"",
		"   ",
	}
	for _, q := range denied {
		if err := Check("sqlite", q); err == nil {
			t.Errorf("query %q should be denied in read-only mode", q)
		}
	}
}

// TestCheckSQLWithAllowOps 覆盖 --allow-ops 的类别放行与安全限制。
func TestCheckSQLWithAllowOps(t *testing.T) {
	cases := []struct {
		name  string
		query string
		ops   []string
		want  bool
	}{
		{"dml insert", "insert into t values (1)", []string{"dml"}, true},
		{"dml update", "update t set a = 1", []string{"dml"}, true},
		{"dml delete trailing semicolon", "delete from t where id = 1;", []string{"dml"}, true},
		{"dml does not allow ddl", "create table t(id int)", []string{"dml"}, false},
		{"ddl create database", "create database trae", []string{"ddl"}, true},
		{"ddl does not allow dml", "insert into t values (1)", []string{"ddl"}, false},
		{"all allows both", "insert into t values (1)", []string{"all"}, true},
		{"all allows ddl", "drop table t", []string{"all"}, true},
		{"dcl grant", "grant select on t to u", []string{"dcl"}, true},
		{"ddl does not allow dcl", "grant select on t to u", []string{"ddl"}, false},
		{"tcl commit", "commit", []string{"tcl"}, true},
		{"tcl begin", "begin", []string{"tcl"}, true},
		{"tcl lock table", "lock table t in exclusive mode", []string{"tcl"}, true},
		{"tcl set transaction", "set transaction read write", []string{"tcl"}, true},
		{"utility set", "set search_path = public", []string{"utility"}, true},
		{"tcl does not allow utility set", "set search_path = public", []string{"tcl"}, false},
		{"utility vacuum", "vacuum t", []string{"utility"}, true},
		{"ddl rename", "rename table a to b", []string{"ddl"}, true},
		{"all allows unknown statement", "dbcc checkdb", []string{"all"}, true},
		{"unknown statement denied", "dbcc checkdb", []string{"ddl"}, false},
		{"dql select always allowed", "select 1", []string{"dql"}, true},
		{"multi statement still denied", "insert into t values (1); delete from t", []string{"dml"}, false},
		{"with insert allowed by dml", "with x as (select 1) insert into t select * from x", []string{"dml"}, true},
		{"with insert denied without dml", "with x as (select 1) insert into t select * from x", []string{"ddl"}, false},
		{"explain analyze delete allowed by dml", "explain analyze delete from t", []string{"dml"}, true},
		{"locking read allowed by dml", "select * from t for update", []string{"dml"}, true},
		{"locking read denied without dml", "select * from t for update", nil, false},
		{"select into outfile always denied", "select * into outfile '/tmp/x' from t", []string{"all"}, false},
	}
	for _, tc := range cases {
		err := CheckWithOps("mysql", tc.query, tc.ops)
		if tc.want && err != nil {
			t.Errorf("%s: query %q should be allowed with %v, got: %v", tc.name, tc.query, tc.ops, err)
		}
		if !tc.want && err == nil {
			t.Errorf("%s: query %q should be denied with %v", tc.name, tc.query, tc.ops)
		}
	}
}

// TestCheckRedisAllCommands 覆盖 Redis 不再参与分类：所有非空命令默认放行。
func TestCheckRedisAllCommands(t *testing.T) {
	allowed := []string{
		"GET user:1",
		"PING",
		"HGETALL user:1",
		"SCAN 0 MATCH user:* COUNT 10",
		"SET k v",
		"DEL k",
		"HSET h f v",
		"FLUSHALL",
		"EVAL \"return 1\" 0",
		"KEYS *",
	}
	for _, q := range allowed {
		for _, ops := range [][]string{nil, {"dml"}, {"all"}} {
			if err := CheckWithOps("redis", q, ops); err != nil {
				t.Errorf("command %q should be allowed (allow-ops=%v), got: %v", q, ops, err)
			}
		}
	}
	if err := Check("redis", "   "); err == nil {
		t.Fatal("empty command must still be denied")
	}
}
