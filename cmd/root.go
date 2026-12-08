// Package cmd 实现 CLI 主流程：解析参数 → 解析密码 → 校验 → 只读检查 → 执行 → 输出。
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

// Run 执行 CLI 并返回进程退出码。
//
// 返回值写成 `(code int)` 是“命名返回值”：
// 函数内部可以直接给 code 赋值，defer 里也能通过 &code 修改它。
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int) {
	// 顶层兜底：把意外 panic 转成结构化 INTERNAL 错误。
	//
	// defer 的执行顺序是“后进先出”（LIFO）。
	// 这里最先注册，所以最后执行；后面注册的 d.Close()、cancel() 会先运行，
	// 保证连接在错误输出之前已经释放。
	//
	// 注意 recover() 只有在“直接 deferred 的函数”里调用才有效，
	// 所以这里写 defer recoverPanic(...)，而不是 defer func(){ recoverPanic(...) }()。
	defer recoverPanic(stdout, &code)

	// FlagSet 相当于一个独立的 flag 集合。
	// ContinueOnError 表示解析失败时返回 error，而不是直接退出进程。
	// SetOutput(io.Discard) 屏蔽 flag 包默认打印到 stderr 的错误文本。
	fs := flag.NewFlagSet("dbcli", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	// var (...) 一次声明多个局部变量，后面 &typ 取地址交给 flag 绑定。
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
		allowOps string
		help     bool
		schema   bool
	)

	// 同一个变量可以绑定到多个 flag 名上，实现短别名：
	// 解析 -t 和 --type 都会写入 typ。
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
	fs.StringVar(&allowOps, "allow-ops", "", "")
	fs.BoolVar(&help, "help", false, "")
	fs.BoolVar(&help, "h", false, "")
	fs.BoolVar(&schema, "schema", false, "")

	if err := fs.Parse(args); err != nil {
		fail(stdout, driver.New(driver.CodeInvalidArgs, err.Error(), "运行 dbcli --help 查看参数用法"))
		return 2
	}

	// fs.Visit 只遍历“用户显式设置过”的 flag。
	// 这里记录参数名，用来区分“没传”和“传了默认值”。
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	// --help / --schema 命中时短路：不校验必填参数，直接输出并返回 0。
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

	// 多返回值：password 是字符串，err 是错误。
	password, err := resolvePassword(pwd, pwdFile, stdin)
	if err != nil {
		fail(stdout, driver.New(driver.CodeInvalidArgs, err.Error(), "使用 DBCLI_PWD 环境变量、--pwd-file 或 --pwd - 传递密码"))
		return 2
	}

	// 结构体字面量：字段名: 值，按名字初始化，顺序无所谓。
	// 未写出的字段取零值（字符串 ""、int 0、bool false）。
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
		AllowOps: allowOps,
	})
	if err != nil {
		fail(stdout, driver.New(driver.CodeInvalidArgs, err.Error(), "运行 dbcli --help 查看参数用法"))
		return 2
	}

	// 只读校验在建立连接之前进行：未放行的写语句不会碰到数据库。
	// 默认只读；传 --allow-ops 后仅放开指定类别。
	// 被拒绝时把原始 SQL 放进 ManualSQL，供 Agent 提示用户手动执行。
	if err := guard.CheckWithOps(cfg.Type, cfg.Query, cfg.AllowOps); err != nil {
		e := driver.New(driver.CodeQueryDenied, err.Error(), "默认只读，已阻止未放行的操作；确需执行请显式传 --allow-ops <类别>（dql,dml,ddl,dcl,tcl,utility 或 all），或将 error.manual_sql 交给用户手动执行")
		e.ManualSQL = cfg.Query
		fail(stdout, e)
		return 1
	}

	// 根据类型创建驱动，返回的是 Driver 接口。
	d, err := driver.NewForType(cfg.Type)
	if err != nil {
		fail(stdout, asCLIError(err))
		return exitCode(asCLIError(err))
	}

	// context.WithTimeout 创建一个带截止时间的上下文；
	// 所有支持 context 的驱动调用都会在超时后被取消。
	// cancel 必须调用（通常 defer），否则会泄漏计时器资源。
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Timeout)*time.Second)
	defer cancel()

	start := time.Now()
	if err := d.Open(ctx, *cfg); err != nil {
		// *cfg 解引用，把 Config 值传给 Open。
		e := asCLIError(err)
		fail(stdout, e)
		return exitCode(e)
	}
	// 连接成功后才注册 Close，避免 Close 一个从未打开的连接。
	defer d.Close()

	res, err := d.Exec(ctx, cfg.Query, cfg.MaxRows)
	if err != nil {
		e := asCLIError(err)
		fail(stdout, e)
		return exitCode(e)
	}
	// time.Since 返回 time.Duration；Milliseconds() 转成毫秒整数。
	res.ElapsedMS = time.Since(start).Milliseconds()

	if err := output.Success(stdout, cfg.Type, res, cfg.Format); err != nil {
		return 1
	}
	return 0
}

// resolvePassword 按文档约定的优先级取密码：
// --pwd > DBCLI_PWD > --pwd-file > --pwd -（stdin）。
func resolvePassword(pwd, pwdFile string, stdin io.Reader) (string, error) {
	if pwd != "" && pwd != "-" {
		return pwd, nil
	}
	// os.Getenv 读取环境变量；不存在时返回空字符串。
	if env := os.Getenv("DBCLI_PWD"); env != "" {
		return env, nil
	}
	if pwdFile != "" {
		// os.ReadFile 一次读出整个文件，返回 []byte。
		b, err := os.ReadFile(pwdFile)
		if err != nil {
			// %v 用默认格式输出错误（等价于 err.Error()）。
			return "", fmt.Errorf("failed to read --pwd-file: %v", err)
		}
		// TrimRight 去掉末尾所有的 \r 和 \n。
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

// recoverPanic 必须在 defer 中“直接”调用，recover() 才会生效。
func recoverPanic(w io.Writer, code *int) {
	r := recover()
	if r == nil {
		return // 没有发生 panic
	}
	output.Error(w, driver.New(driver.CodeInternal, fmt.Sprintf("internal panic: %v", r), "内部错误；请重试，若持续出现请反馈"))
	// code 是 *int，*code = 1 修改的是 Run 的命名返回值。
	*code = 1
}

// asCLIError 尝试从错误链中提取 *driver.CLIError。
//
// errors.As 会沿着 Unwrap 链查找指定类型；找到后把值写入第二个参数
// （这里 ce 是 *CLIError 的指针，所以传 &ce）。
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

// isTerminal 判断输出目标是不是终端设备。
//
// `w.(*os.File)` 是类型断言：如果 w 实际类型是 *os.File，ok 为 true。
// 用 `f, ok := ...` 的“comma ok”形式可以避免断言失败时 panic。
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	// ModeCharDevice 位表示字符设备（终端）。
	return fi.Mode()&os.ModeCharDevice != 0
}
