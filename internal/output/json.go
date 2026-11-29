// Package output 负责把查询结果序列化为 JSON 或表格。
package output

import (
	"encoding/json"
	"io"

	"dbcli/internal/driver"
)

// sqlSuccess 是 SQL 查询成功的 JSON 结构。
//
// 结构体字段首字母大写才会被 encoding/json 导出；
// 反引号里的 tag 指定 JSON 字段名。
type sqlSuccess struct {
	OK        bool     `json:"ok"`
	Type      string   `json:"type"`
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	RowCount  int      `json:"row_count"`
	Truncated bool     `json:"truncated"`
	ElapsedMS int64    `json:"elapsed_ms"`
}

// redisSuccess 是 Redis 查询成功的 JSON 结构。
type redisSuccess struct {
	OK        bool   `json:"ok"`
	Type      string `json:"type"`
	Result    any    `json:"result"`
	Truncated bool   `json:"truncated"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

// failure 是统一错误 envelope。
type failure struct {
	OK    bool             `json:"ok"`
	Error *driver.CLIError `json:"error"`
}

// Success 按 format 输出结果。
//
// io.Writer 是接口：只要是“能写入的东西”（os.Stdout、bytes.Buffer、文件）都行。
func Success(w io.Writer, typ string, res *driver.Result, format string) error {
	if format == "table" {
		if typ == "redis" {
			return writeRedisTable(w, res)
		}
		return writeTable(w, res)
	}

	if typ == "redis" {
		return writeJSON(w, redisSuccess{
			OK:        true,
			Type:      typ,
			Result:    res.Raw,
			Truncated: res.Truncated,
			ElapsedMS: res.ElapsedMS,
		})
	}

	// nil 切片会被 JSON 编码成 null；这里替换成空切片，
	// 保证输出永远是 []，Agent 更好处理。
	cols := res.Columns
	if cols == nil {
		cols = []string{}
	}
	rows := res.Rows
	if rows == nil {
		rows = [][]any{}
	}
	return writeJSON(w, sqlSuccess{
		OK:        true,
		Type:      typ,
		Columns:   cols,
		Rows:      rows,
		RowCount:  res.RowCount,
		Truncated: res.Truncated,
		ElapsedMS: res.ElapsedMS,
	})
}

// Error 输出结构化错误。
func Error(w io.Writer, e *driver.CLIError) {
	if e == nil {
		e = driver.New(driver.CodeInternal, "unknown error", "")
	}
	// 写错误失败也无法再报错，用 _ 显式忽略。
	_ = writeJSON(w, failure{OK: false, Error: e})
}

// writeJSON 用 Encoder 写一行紧凑 JSON。
// SetEscapeHTML(false) 避免把 < > & 转义，输出更易读。
func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
