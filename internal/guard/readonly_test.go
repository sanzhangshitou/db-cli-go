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

func TestCheckRedisReadOnly(t *testing.T) {
	allowed := []string{
		"GET user:1",
		"PING",
		"MGET a b",
		"HGET user:1 name",
		"HGETALL user:1",
		"SCAN 0 MATCH user:* COUNT 10",
		"TTL k",
		"TYPE k",
		"EXISTS k",
	}
	for _, q := range allowed {
		if err := Check("redis", q); err != nil {
			t.Errorf("command %q should be allowed, got: %v", q, err)
		}
	}

	denied := []string{
		"SET k v",
		"DEL k",
		"FLUSHALL",
		"EVAL \"return 1\" 0",
		"KEYS *", // high CPU on large keyspaces
		"",
	}
	for _, q := range denied {
		if err := Check("redis", q); err == nil {
			t.Errorf("command %q should be denied in read-only mode", q)
		}
	}
}
