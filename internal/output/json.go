package output

import (
	"encoding/json"
	"io"

	"dbcli/internal/driver"
)

type sqlSuccess struct {
	OK        bool     `json:"ok"`
	Type      string   `json:"type"`
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	RowCount  int      `json:"row_count"`
	Truncated bool     `json:"truncated"`
	ElapsedMS int64    `json:"elapsed_ms"`
}

type redisSuccess struct {
	OK        bool   `json:"ok"`
	Type      string `json:"type"`
	Result    any    `json:"result"`
	Truncated bool   `json:"truncated"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

type failure struct {
	OK    bool             `json:"ok"`
	Error *driver.CLIError `json:"error"`
}

// Success writes a query result in the requested format.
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

// Error writes the structured error envelope.
func Error(w io.Writer, e *driver.CLIError) {
	if e == nil {
		e = driver.New(driver.CodeInternal, "unknown error", "")
	}
	_ = writeJSON(w, failure{OK: false, Error: e})
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
