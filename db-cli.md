# 通用数据库查询 CLI（Agent 专用）技术方案

> 版本：v0.2（`--addr` 统一改为 `--host`，合入 `--help` 设计）  
> 状态：草案  
> 目标读者：开发、测试、运维  
> 关联场景：AI Agent 通过子进程直接调用 CLI，查询 MySQL / PostgreSQL / Redis

---

## 1. 背景与目标

### 1.1 背景

AI Agent 需要一种**统一、可预测、机器可消费**的方式连接多种数据库并执行查询。当前痛点：

- 不同数据库客户端（`mysql`、`psql`、`redis-cli`）参数与输出格式各异，Agent 难以用同一套模板调用。
- 人类友好的输出（表格、颜色、分页）会消耗 Agent 上下文窗口，且难以稳定解析。
- 错误信息非结构化，Agent 无法据此自动纠错或重试。
- 陌生 CLI 的发现成本高，Agent 往往需要试错多次才能构造出正确调用。

### 1.2 目标

开发一个单二进制 CLI 工具 `dbcli`，满足：

1. **统一参数集**：通过 `--type` 切换 `mysql` / `pgsql` / `redis`，其余参数保持一致。
2. **Agent 原生输出**：默认输出稳定 JSON；人类格式需显式开启。
3. **结构化错误**：有限错误码 + 可操作 suggestion + 约定退出码。
4. **自描述**：`--help` / `--schema` 提供机器可读的能力描述，Agent 一次探测即可构造调用。
5. **安全默认**：只读白名单、行数上限、超时、密码不明文落命令行。
6. **零依赖分发**：交叉编译产出 Linux/macOS/Windows 单文件二进制。

### 1.3 非目标（本期不做）

- 不做交互式 shell / REPL。
- 不做 MCP Server（明确采用纯 CLI 调用模式）。
- 不做连接池复用（进程短生命周期，每次调用新建连接）。
- 不做复杂 SQL 解析器（只读校验采用首关键字 + 简单规则）。
- 不做结果流式输出（首期全量读入后截断）。

---

## 2. 语言选型：Go

### 2.1 结论

**选用 Go**。

### 2.2 理由

| 维度 | 说明 |
| :--- | :--- |
| 驱动生态 | MySQL（`go-sql-driver/mysql`）、PostgreSQL（`pgx`）、Redis（`go-redis`）均为事实标准，成熟稳定。 |
| 统一抽象 | SQL 双后端共享 `database/sql` 心智模型，易于抽象统一 `Driver` 接口。 |
| 进程模型 | Agent 每次调用启动新进程，短生命周期，无长运行 GC 顾虑。 |
| 交叉编译 | `GOOS/GOARCH` 一行命令产出三平台静态二进制，CI 简单。 |
| 开发效率 | 逻辑为“解析参数 → 建连 → 执行 → 序列化”，Go 直白、迭代快。 |

### 2.3 为什么不选 Rust

Rust 同样可行，但三个后端对应 `mysql` / `postgres` / `redis` 三套异构 trait，抽象成本高；本工具为 I/O 密集型短进程，Rust 的性能与确定性内存优势回报不成比例。除非后续对二进制体积、启动延迟有量化极致要求，否则不切换。

---

## 3. CLI 参数契约

### 3.1 调用示例

```bash
# SQL 类
dbcli --type mysql --host 127.0.0.1 --port 3306 --user root --pwd *** --database app --query "select now()"
dbcli --type pgsql --host 127.0.0.1 --port 5432 --user postgres --pwd *** --database app --query "select now()"

# Redis
dbcli --type redis --host 127.0.0.1 --port 6379 --pwd *** --db 0 --query "HGETALL user:1"
```

### 3.2 参数表

| 参数 | 别名 | 必填 | 默认 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| `--type` | `-t` | 是 | — | `mysql` / `pgsql`（接受 `postgres` 别名）/ `redis` |
| `--host` | `-H` | 是 | — | 主机名或 IP |
| `--port` | `-P` | 否 | 按 type 回填：3306 / 5432 / 6379 | 端口 |
| `--user` | `-u` | 否 | Redis 为 `default` | 用户名 |
| `--pwd` | — | 否 | — | 密码，**不推荐**；优先 env/file/stdin |
| `--database` | `-d` | 否 | — | MySQL / PostgreSQL 库名 |
| `--db` | — | 否 | `0` | Redis 逻辑库编号 |
| `--query` | `-q` | 是 | — | SQL 类为 SQL；Redis 为命令字符串 |
| `--sql` | — | 否 | — | `--query` 的别名，贴合直觉 |
| `--format` | — | 否 | `json` | `json` / `table` |
| `--max-rows` | — | 否 | `1000` | 结果行数上限 |
| `--timeout` | — | 否 | `30` | 秒 |
| `--read-only` | — | 否 | `false`（文档强推开启） | 只读白名单校验 |
| `--help` | `-h` | 否 | — | 输出帮助；stdout 非 TTY 时自动输出 JSON 版；退出码 0 |
| `--schema` | — | 否 | — | 输出机器可读的能力描述后退出 |

### 3.3 参数解析规则

- **先解析 `--type`，再回填 `--port` / `--user` 默认值**，不依赖 flag 库静态默认值（解析顺序不确定）。
- `--sql` 与 `--query` 同时出现时报 `INVALID_ARGS`。
- `--pwd` 优先级：`--pwd` > `DBCLI_PWD` 环境变量 > `--pwd-file` > `--pwd -`（stdin）。文档标注 `--pwd` 为不推荐。
- `--help` / `--schema` 命中时**短路**，不校验其余必填参数，直接输出并退出 0。

### 3.4 `--help` 行为

`--help` 是 Agent 场景下的**第一优先级功能**。Agent 遇到陌生 CLI，第一步几乎必然是 `dbcli --help`；如果这一步拿不到可靠信息，后续调用都是盲猜。因此 `--help` 不能只依赖 flag 库默认输出，必须专门设计。

#### 3.4.1 按 stdout 是否 TTY 分流

| 场景 | stdout 是 TTY？ | 输出格式 |
| :--- | :--- | :--- |
| 人类在终端敲 `dbcli --help` | 是 | 人类友好的对齐文本 |
| Agent 通过子进程调用（stdout 被捕获） | 否 | **结构化 JSON** |

Agent 天然走非 TTY 路径，自动拿到机器可读的 help；人类调试时自动拿到可读文本，无需额外 flag。同时保留显式覆盖：

- `--help --format json`：强制 JSON（TTY 下也输出 JSON）
- `--help --format text`：强制文本（非 TTY 下也输出文本）

#### 3.4.2 JSON 版 `--help` 结构

```json
{
  "name": "dbcli",
  "version": "0.2.0",
  "description": "Universal database query CLI for AI agents. Supports MySQL, PostgreSQL, Redis.",
  "usage": "dbcli --type <type> --host <host> [--port <port>] [--user <user>] [--pwd <pwd>] --query <query>",
  "args": [
    {"name": "type", "alias": "-t", "required": true, "type": "enum", "enum": ["mysql", "pgsql", "redis"], "description": "Database type"},
    {"name": "host", "alias": "-H", "required": true, "type": "string", "description": "Hostname or IP"},
    {"name": "port", "alias": "-P", "required": false, "type": "int", "default_by_type": {"mysql": 3306, "pgsql": 5432, "redis": 6379}, "description": "Port"},
    {"name": "user", "alias": "-u", "required": false, "type": "string", "default_by_type": {"redis": "default"}, "description": "Username"},
    {"name": "pwd", "required": false, "type": "string", "description": "Password. NOT RECOMMENDED. Prefer DBCLI_PWD env or --pwd-file or --pwd -"},
    {"name": "database", "alias": "-d", "required": false, "type": "string", "description": "Database name (MySQL/PostgreSQL only)"},
    {"name": "db", "required": false, "type": "int", "default": 0, "description": "Redis logical DB index"},
    {"name": "query", "alias": "-q", "required": true, "type": "string", "description": "SQL statement (mysql/pgsql) or Redis command (redis)"},
    {"name": "sql", "required": false, "type": "string", "description": "Alias of --query"},
    {"name": "format", "required": false, "type": "enum", "enum": ["json", "table"], "default": "json", "description": "Output format"},
    {"name": "max-rows", "required": false, "type": "int", "default": 1000, "description": "Max rows to return"},
    {"name": "timeout", "required": false, "type": "int", "default": 30, "description": "Timeout in seconds"},
    {"name": "read-only", "required": false, "type": "bool", "default": false, "description": "Enforce read-only whitelist (recommended)"},
    {"name": "help", "alias": "-h", "required": false, "type": "bool", "default": false, "description": "Print help. JSON when stdout is not a TTY"},
    {"name": "schema", "required": false, "type": "bool", "default": false, "description": "Print machine-readable schema and exit"}
  ],
  "examples": [
    {"description": "MySQL: query current time", "cmd": "dbcli --type mysql --host 127.0.0.1 --port 3306 --user root --pwd $DBCLI_PWD --database app --query \"select now()\""},
    {"description": "PostgreSQL: query current time", "cmd": "dbcli --type pgsql --host 127.0.0.1 --port 5432 --user postgres --pwd $DBCLI_PWD --database app --query \"select now()\""},
    {"description": "Redis: read a hash", "cmd": "dbcli --type redis --host 127.0.0.1 --port 6379 --pwd $DBCLI_PWD --db 0 --query \"HGETALL user:1\""}
  ],
  "output_schema": {
    "success_sql": {"ok": true, "type": "mysql", "columns": ["..."], "rows": [["..."]], "row_count": 1, "truncated": false, "elapsed_ms": 3},
    "success_redis": {"ok": true, "type": "redis", "result": "any", "elapsed_ms": 1},
    "error": {"ok": false, "error": {"code": "CONN_REFUSED", "message": "...", "suggestion": "..."}}
  },
  "error_codes": ["INVALID_ARGS", "CONN_REFUSED", "CONN_TIMEOUT", "AUTH_FAILED", "QUERY_SYNTAX", "QUERY_DENIED", "QUERY_TIMEOUT", "ROW_LIMIT", "INTERNAL"],
  "exit_codes": {"0": "success", "1": "business error", "2": "invalid args"}
}
```

关键点：**`--help` 的 JSON 已包含 `output_schema` 和 `error_codes`**——Agent 读一次 help，就同时知道了「怎么调」和「返回长什么样、错了怎么认」。

#### 3.4.3 文本版 `--help` 内容

即使人类友好的文本版，也按 Agent 能理解的方式组织，不写散文：

```
dbcli v0.2.0 — Universal database query CLI for AI agents

USAGE
  dbcli --type <type> --host <host> [--port <port>] [--user <user>] [--pwd <pwd>] --query <query>

TYPES
  mysql     MySQL         default port 3306
  pgsql     PostgreSQL    default port 5432  (alias: postgres)
  redis     Redis         default port 6379

ARGS
  -t, --type       enum     required   mysql | pgsql | redis
  -H, --host       string   required   hostname or IP
  -P, --port       int      optional   default per type (3306/5432/6379)
  -u, --user       string   optional   redis default: "default"
      --pwd        string   optional   NOT RECOMMENDED; prefer DBCLI_PWD / --pwd-file / --pwd -
  -d, --database   string   optional   MySQL/PostgreSQL only
      --db         int      optional   redis logical DB, default 0
  -q, --query      string   required   SQL or Redis command
      --sql        string   optional   alias of --query
      --format     enum     optional   json (default) | table
      --max-rows   int      optional   default 1000
      --timeout    int      optional   seconds, default 30
      --read-only  bool     optional   enforce read-only whitelist (recommended)
  -h, --help       bool     optional   print help (JSON when not a TTY)
      --schema     bool     optional   print machine-readable schema and exit

EXAMPLES
  MySQL:  dbcli -t mysql  -H 127.0.0.1 -P 3306 -u root     --pwd $DBCLI_PWD -d app -q "select now()"
  PgSQL:  dbcli -t pgsql  -H 127.0.0.1 -P 5432 -u postgres --pwd $DBCLI_PWD -d app -q "select now()"
  Redis:  dbcli -t redis  -H 127.0.0.1 -P 6379              --pwd $DBCLI_PWD --db 0 -q "HGETALL user:1"

OUTPUT (default JSON)
  success (sql):   {"ok":true,"type":"mysql","columns":[...],"rows":[[...]],"row_count":1,"truncated":false,"elapsed_ms":3}
  success (redis): {"ok":true,"type":"redis","result":...,"elapsed_ms":1}
  error:           {"ok":false,"error":{"code":"CONN_REFUSED","message":"...","suggestion":"..."}}

ERROR CODES
  INVALID_ARGS  CONN_REFUSED  CONN_TIMEOUT  AUTH_FAILED  QUERY_SYNTAX
  QUERY_DENIED  QUERY_TIMEOUT ROW_LIMIT     INTERNAL

EXIT CODES
  0 success   1 business error   2 invalid args

Run `dbcli --schema` for a strict machine-readable contract.
```

#### 3.4.4 退出码

`--help` 是**正常请求**，不是错误：

- `dbcli --help` → 退出码 **0**
- `dbcli --schema` → 退出码 **0**
- `dbcli`（缺必填参数、无 help）→ 退出码 **2**（`INVALID_ARGS`）

### 3.5 `--help` 与 `--schema` 分工

| | `--help` | `--schema` |
| :--- | :--- | :--- |
| 定位 | 发现工具、学习用法 | 严格契约、供程序化校验 |
| 默认格式 | TTY→文本 / 非 TTY→JSON | 始终 JSON |
| 内容 | 参数 + 示例 + 输出样例 + 错误码 | 纯 schema，字段类型更严格，不含示例散文 |
| 消费者 | Agent 首探、人类 | Agent 构造调用前做严格校验 |
| 退出码 | 0 | 0 |

两者有重叠（都含参数表和错误码），这是**有意冗余**：Agent 只调 `--help` 也能工作，`--schema` 是更严格的补充，不是必需路径。

### 3.6 `--schema` 输出（示例）

```json
{
  "name": "dbcli",
  "version": "0.2.0",
  "types": ["mysql", "pgsql", "redis"],
  "args": [
    {"name": "type", "required": true, "enum": ["mysql", "pgsql", "redis"]},
    {"name": "host", "required": true},
    {"name": "query", "required": true}
  ],
  "output_format": "json",
  "error_codes": ["INVALID_ARGS", "CONN_REFUSED", "AUTH_FAILED", "QUERY_SYNTAX", "QUERY_DENIED", "QUERY_TIMEOUT", "ROW_LIMIT", "INTERNAL"]
}
```

---

## 4. 输出契约（Agent 友好）

### 4.1 原则

- **默认 JSON**，结构在同一主版本内稳定。
- 人类表格仅在 `--format table` 时输出，不进入默认路径。
- 成功与失败使用统一 envelope（`ok` 字段区分）。
- 字段名统一 `snake_case`。

### 4.2 成功（SQL 类）

```json
{
  "ok": true,
  "type": "mysql",
  "columns": ["now()"],
  "rows": [["2026-11-29 10:00:00"]],
  "row_count": 1,
  "truncated": false,
  "elapsed_ms": 3
}
```

### 4.3 成功（Redis）

Redis 返回值形态异构（string / array / integer / null），**不套 columns/rows**，原样放入 `result`：

```json
{
  "ok": true,
  "type": "redis",
  "result": {"field1": "v1", "field2": "v2"},
  "elapsed_ms": 1
}
```

`result` 的类型与 Redis 协议返回一致，Agent 按命令语义解析。

### 4.4 失败（统一结构）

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

### 4.5 错误码表

| code | 含义 | 典型触发 |
| :--- | :--- | :--- |
| `INVALID_ARGS` | 参数缺失/非法 | type 不认识、`--sql` 与 `--query` 同现 |
| `CONN_REFUSED` | 连接被拒 | 端口未监听 |
| `CONN_TIMEOUT` | 连接超时 | 网络不通 / 防火墙 |
| `AUTH_FAILED` | 认证失败 | 用户名密码错误 |
| `QUERY_SYNTAX` | 查询语法错误 | SQL 解析失败 |
| `QUERY_DENIED` | 只读模式拒绝 | 写操作 |
| `QUERY_TIMEOUT` | 查询超时 | 超过 `--timeout` |
| `ROW_LIMIT` | 结果被截断 | 超过 `--max-rows`（`ok` 仍为 `true`，`truncated: true`） |
| `INTERNAL` | 兜底 | 未分类错误 |

### 4.6 退出码

| 退出码 | 含义 |
| :--- | :--- |
| `0` | 成功（含 `ROW_LIMIT` 截断、`--help`、`--schema`） |
| `1` | 业务错误（连接、查询、权限等） |
| `2` | 参数错误（`INVALID_ARGS`） |

Agent 可据退出码做粗粒度分流，再读 JSON `error.code` 做精细处理。

---

## 5. 代码架构

### 5.1 目录结构

```
dbcli/
├── main.go
├── cmd/
│   ├── root.go            # 参数解析、校验、按 type 分发
│   └── help.go            # --help / --schema 输出（TTY 分流）
├── internal/
│   ├── config/
│   │   └── config.go      # 参数 → 规范化 Config
│   ├── driver/
│   │   ├── driver.go      # Driver 接口 + Result + 错误码
│   │   ├── mysql.go
│   │   ├── postgres.go
│   │   └── redis.go
│   ├── output/
│   │   ├── json.go
│   │   └── table.go
│   └── guard/
│       └── readonly.go    # SQL / Redis 只读白名单
└── go.mod
```

### 5.2 统一驱动接口

```go
type Driver interface {
    Open(ctx context.Context, cfg Config) error
    Exec(ctx context.Context, query string, maxRows int) (*Result, error)
    Close() error
}

type Result struct {
    Columns   []string `json:"columns,omitempty"`
    Rows      [][]any  `json:"rows,omitempty"`
    RowCount  int      `json:"row_count,omitempty"`
    Truncated bool     `json:"truncated"`
    Raw       any      `json:"result,omitempty"` // Redis 专用
    ElapsedMS int64    `json:"elapsed_ms"`
}
```

- `cmd` 层只依赖 `Driver` 接口。
- MySQL 与 PostgreSQL 共享 `scanRows(*sql.Rows, maxRows int)`：用 `rows.Columns()` 取列名，`rows.Scan` 到 `[]any`，处理 `NULL`（`sql.NullString` / `*any`），`[]byte` 转 `string`。
- Redis 独立实现 `Exec`，结果放入 `Result.Raw`。

### 5.3 错误映射

驱动层返回带 `code` 的错误：

```go
type CLIError struct {
    Code       string `json:"code"`
    Message    string `json:"message"`
    Suggestion string `json:"suggestion"`
}
```

`cmd` 层统一捕获，输出 4.4 的 envelope，并按 4.5 映射退出码。

### 5.4 TTY 检测

使用 `golang.org/x/term`（或 `os.Stdout.Stat()` 判断 `ModeCharDevice`）检测 stdout 是否为 TTY，仅影响 `--help` 的默认输出格式与 `--format` 缺省行为，不影响查询结果输出（查询结果**始终** JSON，除非显式 `--format table`）。

---

## 6. 安全边界

Agent 场景下 CLI 输入视为不可信，必须默认收紧：

1. **只读白名单**
   - SQL：仅允许 `SELECT`、`SHOW`、`DESCRIBE`、`EXPLAIN`、`WITH`（递归体不含 DML）。采用首关键字 + 简单规则判断，不追求完整 SQL 解析。
   - Redis：仅允许 `GET`、`MGET`、`HGET`、`HGETALL`、`SCAN`、`KEYS`（慎）、`TTL`、`TYPE`、`EXISTS`、`PING` 等读命令；写命令（`SET`、`DEL`、`FLUSHALL` 等）默认拒绝，返回 `QUERY_DENIED`。
2. **禁止多语句**：只读模式下拒绝含 `;` 的查询。
3. **行数上限**：`--max-rows` 默认 1000，超出置 `truncated: true`，避免撑爆 Agent 上下文。
4. **超时**：`--timeout` 默认 30s，通过 `context.WithTimeout` 传递到驱动层。
5. **密码不落明文命令行**：优先 `DBCLI_PWD` / `--pwd-file` / `--pwd -`（stdin）；`--pwd` 保留但文档标注不推荐。
6. **输入校验**：`--type` 枚举校验、`--port` 范围校验、`--db` 非负校验，非法即 `INVALID_ARGS`。

---

## 7. 分阶段实施

| 阶段 | 内容 | 验收标准 |
| :--- | :--- | :--- |
| **P0 骨架** | `cmd` 参数解析、Config 规范化、错误码定义、JSON envelope、`--help` TTY 分流 | `--type 乱写` 返回 `INVALID_ARGS` 退出码 2；`--help` 在 TTY/非 TTY 下分别输出文本/JSON，退出码 0 |
| **P1 MySQL** | mysql 驱动、共享 `scanRows`、`--query` 执行 | `select now()` 输出正确 JSON |
| **P2 PostgreSQL** | 复用 `database/sql` 逻辑，处理占位符差异（`?` vs `$1`） | 同 P1 |
| **P3 Redis** | `go-redis` 接入，`Result.Raw` 原样输出 | `PING`、`HGETALL` 正确 |
| **P4 Agent 友好** | `--schema` 自描述、错误 suggestion、退出码、`--format table` | Agent 能读 `--schema` 构造调用 |
| **P5 安全** | 只读白名单、密码安全传递、`--max-rows` / `--timeout` | 写操作被拒并返回 `QUERY_DENIED` |
| **P6 分发** | `GOOS/GOARCH` 交叉编译脚本、GitHub Release | 三平台单文件二进制可用 |

**推进策略**：P0 必须先打通 `--help`，因为它是 Agent 的入口，也是 P1 之后所有联调的基础；P0–P2 接着打通 SQL 双后端（共享代码最多，最快验证接口设计）；P3 Redis 因返回形态异构，会倒逼确认 `Result.Raw` 设计；P4–P5 在功能可用后补齐 Agent 契约与安全；P6 收尾分发。

---

## 8. 风险与坑点

| 风险 | 说明 | 应对 |
| :--- | :--- | :--- |
| 参数默认值顺序 | `--port` 依赖 `--type`，flag 库默认值静态 | 先解析 type，再回填默认值 |
| SQL 占位符差异 | MySQL `?`，PostgreSQL `$1` | 驱动层各自处理，接口不暴露占位符细节 |
| `NULL` 扫描 | `database/sql` Scan 到 `any` 需处理 NULL | 共享 `scanRows` 统一用 `*any` / `sql.NullString` |
| Redis 返回异构 | 强套 columns/rows 丢信息 | 用 `Result.Raw` 原样保留协议类型 |
| 只读校验误判 | 简单关键字规则可能漏判/误判 | 文档说明为“尽力而为”，高风险场景建议数据库侧只读账号兜底 |
| 密码泄露 | `--pwd` 进入 shell history / `ps` | 优先 env/file/stdin，`--pwd` 标注不推荐 |
| 大结果集 | 一次查询返回海量数据 | `--max-rows` 截断 + `truncated` 标记 |
| `--help` 格式不一致 | TTY 与非 TTY 输出不同，Agent 误判 | 文档明确分流规则；`--format` 可强制覆盖；JSON 版字段与 `--schema` 保持同源 |

---

## 9. 验收清单

- [ ] `dbcli --help` 在 TTY 下输出文本帮助，退出码 0。
- [ ] `dbcli --help` 在非 TTY（管道/子进程）下输出 JSON 帮助，含 `args` / `examples` / `output_schema` / `error_codes` / `exit_codes`，退出码 0。
- [ ] Agent 仅凭 `dbcli --help` 的 JSON 输出即可构造一次成功的 `select now()` 调用。
- [ ] `dbcli --type mysql --host ... --query "select now()"` 返回 4.2 结构 JSON，退出码 0。
- [ ] `dbcli --type pgsql --host ... --query "select now()"` 同上。
- [ ] `dbcli --type redis --host ... --query "PING"` 返回 4.3 结构 JSON，退出码 0。
- [ ] `--type` 非法返回 `INVALID_ARGS`，退出码 2。
- [ ] 连接失败返回 `CONN_REFUSED` 且含 suggestion（suggestion 文案使用 `--host`）。
- [ ] 只读模式下 `SET` / `INSERT` 返回 `QUERY_DENIED`。
- [ ] 超过 `--max-rows` 时 `truncated: true`，退出码 0。
- [ ] `--schema` 输出可被 Agent 解析的能力描述。
- [ ] Linux / macOS / Windows 三平台二进制可运行。

---

## 10. 后续可选演进（非本期）

- 增加 `--output-file` 支持大结果落盘。
- 增加 `--dry-run` 仅校验参数与只读规则不执行。
- 增加连接测试子命令 `dbcli ping`。
- `--help` 增加 `--help --format md` 输出 Markdown 版，便于粘贴到 Agent prompt。
- 视需求评估是否引入 MCP Server 模式（当前明确不做）。