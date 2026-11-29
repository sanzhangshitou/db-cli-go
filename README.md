# dbcli

面向 AI Agent 的通用数据库查询 CLI。通过统一的参数与稳定的 JSON 输出，一次调用即可查询 MySQL、PostgreSQL、Redis 与 SQLite。

- 默认输出机器可读 JSON，人类表格需显式开启（`--format table`）
- 结构化错误：有限错误码 + 可操作 `suggestion` + 约定退出码
- `--help` / `--schema` 自描述，Agent 一次探测即可构造调用
- 安全默认：只读白名单、行数上限、超时、密码不落命令行
- 单文件二进制，纯 Go 依赖（SQLite 也不例外），支持交叉编译

## 支持的类型

| 类型 | 说明 | 默认端口 | 连接参数 |
| :--- | :--- | :--- | :--- |
| `mysql` | MySQL | 3306 | `--host` `--port` `--user` `--pwd` `--database` |
| `pgsql` | PostgreSQL（别名 `postgres` / `postgresql`） | 5432 | 同上 |
| `redis` | Redis | 6379 | `--host` `--port` `--user`（默认 `default`）`--pwd` `--db` |
| `sqlite` | SQLite 文件 | — | `--database <file>`（必填），host/port/user/pwd 忽略 |

## 构建

需要 Go 1.27+。

```bash
go build -o dbcli .
```

或使用 Makefile：

```bash
make build   # 当前平台
make test    # 运行测试
make dist    # 交叉编译 Linux/macOS/Windows
```

## 快速开始

```bash
# MySQL
dbcli --type mysql --host 127.0.0.1 --port 3306 --user root \
      --pwd "$DBCLI_PWD" --database app --query "select now()"

# PostgreSQL
dbcli --type pgsql --host 127.0.0.1 --port 5432 --user postgres \
      --database app --query "select now()"

# Redis
dbcli --type redis --host 127.0.0.1 --port 6379 --db 0 --query "HGETALL user:1"

# SQLite
dbcli --type sqlite --database ./app.db --query "select * from users limit 10"

# 只读 + 表格输出
dbcli -t sqlite -d ./app.db -q "select * from users" --read-only --format table
```

## 参数

| 参数 | 别名 | 必填 | 默认 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| `--type` | `-t` | 是 | — | `mysql` / `pgsql` / `redis` / `sqlite` |
| `--host` | `-H` | 除 sqlite 外必填 | — | 主机名或 IP |
| `--port` | `-P` | 否 | 按 type 回填 | 3306 / 5432 / 6379；sqlite 忽略 |
| `--user` | `-u` | 否 | redis 为 `default` | 用户名；sqlite 忽略 |
| `--pwd` | — | 否 | — | 密码，不推荐直接写在命令行 |
| `--pwd-file` | — | 否 | — | 从文件读取密码 |
| `--database` | `-d` | sqlite 必填 | — | MySQL/PostgreSQL 库名；SQLite 文件路径 |
| `--db` | — | 否 | `0` | Redis 逻辑库编号 |
| `--query` | `-q` | 是 | — | SQL 或 Redis 命令 |
| `--sql` | — | 否 | — | `--query` 的别名，不可与 `--query` 同用 |
| `--format` | — | 否 | `json` | `json` / `table` |
| `--max-rows` | — | 否 | `1000` | 结果行数上限，超出置 `truncated: true` |
| `--timeout` | — | 否 | `30` | 超时秒数 |
| `--read-only` | — | 否 | `false` | 启用只读白名单（推荐） |
| `--help` | `-h` | 否 | — | 输出帮助；stdout 非 TTY 时自动输出 JSON |
| `--schema` | — | 否 | — | 输出严格机器可读契约 |

### 密码传递优先级

`--pwd` > `DBCLI_PWD` 环境变量 > `--pwd-file` > `--pwd -`（从 stdin 读取）。

推荐：

```bash
export DBCLI_PWD='secret'
dbcli -t mysql -H 127.0.0.1 -u root -d app -q "select 1"

# 或
echo 'secret' | dbcli -t mysql -H 127.0.0.1 -u root -d app -q "select 1" --pwd -
```

## 输出契约

### SQL（mysql / pgsql / sqlite）

```json
{
  "ok": true,
  "type": "sqlite",
  "columns": ["id", "name"],
  "rows": [[1, "alice"]],
  "row_count": 1,
  "truncated": false,
  "elapsed_ms": 3
}
```

### Redis

Redis 返回值形态异构，不套 `columns`/`rows`，原样放入 `result`（`HGETALL` 会转为对象）：

```json
{
  "ok": true,
  "type": "redis",
  "result": {"field1": "v1", "field2": "v2"},
  "elapsed_ms": 1
}
```

### 错误

```json
{
  "ok": false,
  "error": {
    "code": "CONN_REFUSED",
    "message": "dial tcp 127.0.0.1:3306: connect: connection refused",
    "suggestion": "检查 --host/--port 是否正确，数据库是否已启动"
  }
}
```

### 错误码

| code | 含义 |
| :--- | :--- |
| `INVALID_ARGS` | 参数缺失或非法 |
| `CONN_REFUSED` | 连接被拒 |
| `CONN_TIMEOUT` | 连接超时 |
| `AUTH_FAILED` | 认证失败 |
| `QUERY_SYNTAX` | 查询语法错误 |
| `QUERY_DENIED` | 只读模式拒绝 / 权限不足 |
| `QUERY_TIMEOUT` | 查询超时 |
| `ROW_LIMIT` | 结果被截断（`ok` 仍为 `true`，`truncated: true`） |
| `INTERNAL` | 未分类错误 |

### 退出码

| 退出码 | 含义 |
| :--- | :--- |
| `0` | 成功（含截断、`--help`、`--schema`） |
| `1` | 业务错误（连接、查询、权限等） |
| `2` | 参数错误（`INVALID_ARGS`） |

## 自描述

Agent 首次调用建议先执行：

```bash
dbcli --help    # 非 TTY 时输出 JSON：参数、示例、输出样例、错误码
dbcli --schema  # 始终输出 JSON：严格类型契约
```

`--help` 在终端（TTY）下输出文本，在管道/子进程（非 TTY）下输出 JSON；可用 `--help --format json` 或 `--help --format text` 强制覆盖。

## 只读模式

`--read-only` 时：

- SQL（含 SQLite）：仅允许 `SELECT`、`SHOW`、`DESCRIBE`、`EXPLAIN`、`WITH`（递归体不含 DML），并拒绝含 `;` 的多语句
- Redis：仅允许 `GET`、`MGET`、`HGET`、`HGETALL`、`SCAN`、`KEYS`、`TTL`、`TYPE`、`EXISTS`、`PING` 等读命令
- SQLite 额外执行 `PRAGMA query_only = ON`；且不会因路径错误自动创建空库

> 只读校验为“尽力而为”的关键字规则，高风险场景请同时使用数据库侧只读账号。

## 测试

```bash
go test ./... -count=1
```

覆盖：参数规范化、SQLite 驱动 CRUD/NULL/BLOB/截断、只读拦截、错误码映射、CLI 端到端（含 `--help`/`--schema`）。

## 交叉编译

```bash
make dist
# 或
GOOS=linux   GOARCH=amd64 go build -o dist/dbcli-linux-amd64 .
GOOS=darwin  GOARCH=arm64 go build -o dist/dbcli-darwin-arm64 .
GOOS=windows GOARCH=amd64 go build -o dist/dbcli-windows-amd64.exe .
```

SQLite 使用纯 Go 驱动（`modernc.org/sqlite`），交叉编译不需要 CGO。

## 目录结构

```text
.
├── main.go
├── cmd/
│   ├── root.go            # 参数解析、校验、按 type 分发
│   └── help.go            # --help / --schema 输出（TTY 分流）
├── internal/
│   ├── config/            # 参数 → 规范化 Config
│   ├── driver/            # Driver 接口 + mysql/pgsql/redis/sqlite
│   ├── output/            # JSON / table 输出
│   └── guard/             # SQL / Redis 只读白名单
├── db-cli.md              # 技术方案
├── Makefile
└── go.mod
```

## 注意

- 本工具不做交互式 shell、连接池复用与结果流式输出；每次调用为短生命周期进程。
- `--pwd` 会进入 shell history / 进程列表，生产环境请使用环境变量、密码文件或 stdin。

## 许可证

[MIT](LICENSE) © dbcli contributors

