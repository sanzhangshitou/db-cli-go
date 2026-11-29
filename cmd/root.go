package cmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"dbcli/internal/config"
	"dbcli/internal/driver"
	"dbcli/internal/guard"
	"dbcli/internal/output"
)

// Run executes the CLI and returns the process exit code.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int) {
	// Last-resort guard: convert any unexpected panic into a structured error.
	// Defers registered later (connection Close, context cancel) run first, so
	// resources are released before this handler responds.
	defer recoverPanic(stdout, &code)

	fs := flag.NewFlagSet("dbcli", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		typ      string
		host     string
		port     int
		user     string
		pwd      string
		pwdFile  string
		database string
		dbIndex  int
		query    string
		sqlText  string
		format   string
		maxRows  int
		timeout  int
		readOnly bool
		help     bool
		schema   bool
	)

	fs.StringVar(&typ, "type", "", "")
	fs.StringVar(&typ, "t", "", "")
	fs.StringVar(&host, "host", "", "")
	fs.StringVar(&host, "H", "", "")
	fs.IntVar(&port, "port", 0, "")
	fs.IntVar(&port, "P", 0, "")
	fs.StringVar(&user, "user", "", "")
	fs.StringVar(&user, "u", "", "")
	fs.StringVar(&pwd, "pwd", "", "")
	fs.StringVar(&pwdFile, "pwd-file", "", "")
	fs.StringVar(&database, "database", "", "")
	fs.StringVar(&database, "d", "", "")
	fs.IntVar(&dbIndex, "db", 0, "")
	fs.StringVar(&query, "query", "", "")
	fs.StringVar(&query, "q", "", "")
	fs.StringVar(&sqlText, "sql", "", "")
	fs.StringVar(&format, "format", "json", "")
	fs.IntVar(&maxRows, "max-rows", config.DefaultMaxRows, "")
	fs.IntVar(&timeout, "timeout", config.DefaultTimeout, "")
	fs.BoolVar(&readOnly, "read-only", false, "")
	fs.BoolVar(&help, "help", false, "")
	fs.BoolVar(&help, "h", false, "")
	fs.BoolVar(&schema, "schema", false, "")

	if err := fs.Parse(args); err != nil {
		fail(stdout, driver.New(driver.CodeInvalidArgs, err.Error(), "运行 dbcli --help 查看参数用法"))
		return 2
	}

	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	// --help / --schema short-circuit before any required-argument validation.
	if help {
		forceFormat := ""
		if set["format"] {
			forceFormat = strings.ToLower(format)
		}
		return printHelp(stdout, forceFormat, isTerminal(stdout))
	}
	if schema {
		return printSchema(stdout)
	}

	password, err := resolvePassword(pwd, pwdFile, stdin)
	if err != nil {
		fail(stdout, driver.New(driver.CodeInvalidArgs, err.Error(), "使用 DBCLI_PWD 环境变量、--pwd-file 或 --pwd - 传递密码"))
		return 2
	}

	cfg, err := config.Normalize(config.Options{
		Type:     typ,
		Host:     host,
		Port:     port,
		PortSet:  set["port"] || set["P"],
		User:     user,
		Password: password,
		Database: database,
		DB:       dbIndex,
		Query:    query,
		QuerySet: set["query"] || set["q"],
		SQL:      sqlText,
		SQLSet:   set["sql"],
		Format:   format,
		MaxRows:  maxRows,
		Timeout:  timeout,
	})
	if err != nil {
		fail(stdout, driver.New(driver.CodeInvalidArgs, err.Error(), "运行 dbcli --help 查看参数用法"))
		return 2
	}

	// Read-only is always enforced, regardless of --read-only. Write
	// statements are never executed; instead the exact SQL is returned in
	// error.manual_sql so the agent can ask the user to run it manually.
	if err := guard.Check(cfg.Type, cfg.Query); err != nil {
		e := driver.New(driver.CodeQueryDenied, err.Error(), "dbcli 为只读工具，已阻止修改数据；请将 error.manual_sql 交给用户手动执行")
		e.ManualSQL = cfg.Query
		fail(stdout, e)
		return 1
	}

	d, err := driver.NewForType(cfg.Type)
	if err != nil {
		fail(stdout, asCLIError(err))
		return exitCode(asCLIError(err))
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Timeout)*time.Second)
	defer cancel()

	start := time.Now()
	if err := d.Open(ctx, *cfg); err != nil {
		e := asCLIError(err)
		fail(stdout, e)
		return exitCode(e)
	}
	defer d.Close()

	res, err := d.Exec(ctx, cfg.Query, cfg.MaxRows)
	if err != nil {
		e := asCLIError(err)
		fail(stdout, e)
		return exitCode(e)
	}
	res.ElapsedMS = time.Since(start).Milliseconds()

	if err := output.Success(stdout, cfg.Type, res, cfg.Format); err != nil {
		return 1
	}
	return 0
}

// resolvePassword applies the documented precedence:
// --pwd > DBCLI_PWD > --pwd-file > --pwd - (stdin).
func resolvePassword(pwd, pwdFile string, stdin io.Reader) (string, error) {
	if pwd != "" && pwd != "-" {
		return pwd, nil
	}
	if env := os.Getenv("DBCLI_PWD"); env != "" {
		return env, nil
	}
	if pwdFile != "" {
		b, err := os.ReadFile(pwdFile)
		if err != nil {
			return "", fmt.Errorf("failed to read --pwd-file: %v", err)
		}
		return strings.TrimRight(string(b), "\r\n"), nil
	}
	if pwd == "-" {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("failed to read password from stdin: %v", err)
		}
		return strings.TrimRight(string(b), "\r\n"), nil
	}
	return "", nil
}

func fail(w io.Writer, e *driver.CLIError) {
	output.Error(w, e)
}

// recoverPanic must be deferred directly so recover() takes effect.
func recoverPanic(w io.Writer, code *int) {
	r := recover()
	if r == nil {
		return
	}
	output.Error(w, driver.New(driver.CodeInternal, fmt.Sprintf("internal panic: %v", r), "内部错误；请重试，若持续出现请反馈"))
	*code = 1
}

func asCLIError(err error) *driver.CLIError {
	var ce *driver.CLIError
	if errors.As(err, &ce) {
		return ce
	}
	return driver.New(driver.CodeInternal, err.Error(), "")
}

func exitCode(e *driver.CLIError) int {
	if e != nil && e.Code == driver.CodeInvalidArgs {
		return 2
	}
	return 1
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
