// Command dbcli 是面向 AI Agent 的通用数据库查询 CLI 入口。
//
// Go 程序从 main 包的 main 函数开始执行；每个 .go 文件第一行都要声明所属包。
// 同一目录下的 .go 文件通常属于同一个包，可以直接互相访问包内标识符。
package main

import (
	"os"

	// import 路径与 go.mod 里的 module 名对应：module dbcli -> dbcli/cmd。
	"dbcli/cmd"
)

func main() {
	// os.Args 是 []string，第 0 个元素是可执行文件路径，[1:] 才是用户参数。
	// os.Stdin/Stdout/Stderr 是标准输入输出。
	//
	// cmd.Run 返回退出码；os.Exit 会立即结束进程。
	// 因为 Run 内部用 defer 关闭数据库连接，必须先等 Run 返回再 Exit，
	// 否则 defer 不会执行。
	os.Exit(cmd.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
