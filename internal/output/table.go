package output

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"dbcli/internal/driver"
)

func writeTable(w io.Writer, res *driver.Result) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if len(res.Columns) > 0 {
		fmt.Fprintln(tw, strings.Join(res.Columns, "\t"))
	}
	for _, row := range res.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = cell(v)
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if res.Truncated {
		fmt.Fprintln(w, "(truncated)")
	}
	return nil
}

func writeRedisTable(w io.Writer, res *driver.Result) error {
	switch v := res.Raw.(type) {
	case nil:
		fmt.Fprintln(w, "NULL")
	case map[string]any:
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

func cell(v any) string {
	switch t := v.(type) {
	case nil:
		return "NULL"
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(t)
	}
}
