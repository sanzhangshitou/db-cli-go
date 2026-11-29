package driver

import (
	"reflect"
	"testing"
)

// capRedisReply 是纯函数，直接用普通单元测试即可，不需要真实 Redis。
func TestCapRedisReply(t *testing.T) {
	// []any 是“元素类型为任意值”的切片。
	arr := []any{"a", "b", "c", "d"}

	got, truncated := capRedisReply(arr, false, 2)
	if len(got.([]any)) != 2 || !truncated {
		t.Fatalf("expected 2 truncated elements, got %#v truncated=%v", got, truncated)
	}

	got, truncated = capRedisReply(arr, false, 10)
	if len(got.([]any)) != 4 || truncated {
		t.Fatalf("expected no truncation, got %#v truncated=%v", got, truncated)
	}

	// HGETALL counts maxRows as field/value pairs.
	pairs := []any{"f1", "v1", "f2", "v2", "f3", "v3"}
	got, truncated = capRedisReply(pairs, true, 2)
	if len(got.([]any)) != 4 || !truncated {
		t.Fatalf("expected 2 pairs kept, got %#v truncated=%v", got, truncated)
	}

	got, truncated = capRedisReply(pairs, true, 5)
	if len(got.([]any)) != 6 || truncated {
		t.Fatalf("expected no truncation, got %#v truncated=%v", got, truncated)
	}

	if _, truncated = capRedisReply("scalar", false, 1); truncated {
		t.Fatal("scalar reply must not be truncated")
	}
}

// 表驱动测试：cases 里放输入和期望输出。
// reflect.DeepEqual 可以比较两个切片/映射的内容是否完全一致。
func TestSplitCommand(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{`HGETALL user:1`, []string{"HGETALL", "user:1"}},
		{`GET "a b"`, []string{"GET", "a b"}},
		{`GET 'a b'`, []string{"GET", "a b"}},
		{`ECHO "a\"b"`, []string{"ECHO", `a"b`}},
	}
	for _, tc := range cases {
		got, err := splitCommand(tc.in)
		if err != nil {
			t.Fatalf("splitCommand(%q): %v", tc.in, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("splitCommand(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}

	for _, bad := range []string{"", `GET "unterminated`} {
		if _, err := splitCommand(bad); err == nil {
			t.Fatalf("splitCommand(%q) should fail", bad)
		}
	}
}
