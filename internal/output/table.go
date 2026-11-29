package output

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter" // Go 标准库的“弹性制表符”表格输出

	"dbcli/internal/driver"
)

// writeTable 输出 SQL 结果表格。
//
// tabwriter.NewWriter 参数含义：
//   - minwidth=0：单元格最小宽度
//   - tabwidth=4：制表符宽度
//   - padding=2：单元格之间额外留 2 个空格
//   - padchar=' '：用空格填充
func writeTable(w io.Writer, res *driver.Result) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)

	if len(res.Columns) > 0 {
		// strings.Join 用 \t 把列名连起来，tabwriter 会据此对齐。
		fmt.Fprintln(tw, strings.Join(res.Columns, "\t"))
	}
	for _, row := range res.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = cell(v)
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}

	// Flush 必须调用，否则缓冲内容不会真正写出。
	if err := tw.Flush(); err != nil {
		return err
	}
	if res.Truncated {
		fmt.Fprintln(w, "(truncated)")
	}
	return nil
}

// writeRedisTable 输出 Redis 结果：对象按 key/value，数组逐行。
func writeRedisTable(w io.Writer, res *driver.Result) error {
	// 类型 switch：根据 res.Raw 的动态类型选择处理方式。
	switch v := res.Raw.(type) {
	case nil:
		fmt.Fprintln(w, "NULL")
	case map[string]any:
		// map 的遍历顺序是随机的，先收集 key 再排序，保证输出稳定。
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, k := range keys {
			fmt.Fprintf(tw, "%s\t%s\n", k, cell(v[k]))
		}
		return tw.Flush()
	case []any:
		for _, item := range v {
			fmt.Fprintln(w, cell(item))
		}
	default:
		fmt.Fprintln(w, cell(v))
	}
	return nil
}

// cell 把任意值转成表格单元格文本。
func cell(v any) string {
	switch t := v.(type) {
	case nil:
		return "NULL"
	case string:
		return t
	case []byte:
		return string(t)
	default:
		// fmt.Sprint 用默认格式把值转成字符串。
		return fmt.Sprint(t)
	}
}
