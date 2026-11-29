package guard

import "testing"

func TestCheckSQLiteReadOnly(t *testing.T) {
	allowed := []string{
		"select 1",
		"  SELECT id, name FROM t WHERE id = 1",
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
		"",
		"   ",
	}
	for _, q := range denied {
		if err := Check("sqlite", q); err == nil {
			t.Errorf("query %q should be denied in read-only mode", q)
		}
	}
}
