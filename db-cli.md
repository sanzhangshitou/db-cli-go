# 通用数据库查询 CLI（Agent 专用）技术方案

> 版本：v0.3  
> 状态：已实现（Go）  
> 目标读者：开发、测试、运维、AI Agent 集成方  
> 关联场景：AI Agent 通过子进程调用 CLI，只读查询 MySQL / PostgreSQL / Redis / SQLite
>
> **v0.3 变更**
> - 新增 SQLite（`--type sqlite`，纯 Go 驱动，无 CGO）
> - 只读由“可选”改为**强制**：任何写语句都不会执行，`--read-only` 仅保留兼容
> - 写操作返回 `QUERY_DENIED`，并新增 `error.manual_sql`，供 Agent 提示用户手动执行
> - 新增 `--max-rows` / `--timeout` 硬上限，补充会话级只读、超时与行数限制
> - Redis 结果按 `--max-rows` 截断并返回 `truncated`

---

## 1. 背景与目标

### 1.1 背景

AI Agent 需要一种**统一、可预测、机器可消费**的方式连接多种数据库并执行查询。当前痛点：

- 不同数据库客户端（`mysql`、`psql`、`redis-cli`、`sqlite3`）参数与输出格式各异，Agent 难以用同一套模板调用。
- 人类友好的输出（表格、颜色、分页）会消耗 Agent 上下文窗口，且难以稳定解析。
- 错误信息非结构化，Agent 无法据此自动纠错或重试。
- 陌生 CLI 的发现成本高，Agent 往往需要试错多次才能构造出正确调用。
- Agent 直接持有数据库凭据风险高，一旦执行写操作可能破坏数据。

### 1.2 目标

开发一个单二进制 CLI 工具 `dbcli`，满足：

1. **统一参数集**：通过 `--type` 切换 `mysql` / `pgsql` / `redis` / `sqlite`，其余参数保持一致。
2. **强制只读**：任何写语句都不执行，只返回待执行的 SQL，由 Agent 提示用户手动操作。
3. **Agent 原生输出**：默认输出稳定 JSON；人类格式需显式开启。
4. **结构化错误**：有限错误码 + 可操作 `suggestion` + 约定退出码。
5. **自描述**：`--help` / `--schema` 提供机器可读的能力描述，Agent 一次探测即可构造调用。
6. **防失控**：行数上限、查询超时、会话级限制，避免拉取海量数据、长时间占用 CPU 或阻塞数据库。
7. **密码不落命令行**：优先环境变量 / 密码文件 / stdin。
8. **零依赖分发**：交叉编译产出 Linux/macOS/Windows 单文件二进制。

### 1.3 非目标（本期不做）

- **不执行任何写操作**（INSERT/UPDATE/DELETE/DDL、Redis 写命令等）。
- 不做交互式 shell / REPL。
- 不做 MCP Server（明确采用纯 CLI 调用模式）。
- 不做连接池复用（进程短生命周期，每次调用新建连接）。
- 不做完整 SQL 解析器（只读校验采用首关键字 + 简单规则）。
- 不做结果流式输出（最多保留 `--max-rows` 行）。

---

## 2. 语言选型：Go

### 2.1 结论

**选用 Go**。

### 2.2 理由

| 维度 | 说明 |
| :--- | :--- |
| 驱动生态 | MySQL（`go-sql-driver/mysql`）、PostgreSQL（`pgx`）、Redis（`go-redis`）、SQLite（`modernc.org/sqlite`）成熟稳定。 |
| 统一抽象 | SQL 后端共享 `database/sql` 心智模型，易于统一 `Driver` 接口。 |
| 纯 Go 依赖 | SQLite 使用 `modernc.org/sqlite`，不需要 CGO，交叉编译简单。 |
| 进程模型 | Agent 每次调用启动新进程，短生命周期，无长运行 GC 顾虑。 |
| 交叉编译 | `GOOS/GOARCH` 一行命令产出三平台静态二进制。 |
| 开发效率 | 逻辑为“解析参数 → 建连 → 加固会话 → 执行 → 序列化”，Go 直白、迭代快。 |

### 2.3 为什么不选 Rust

Rust 同样可行，但四个后端对应多套异构 trait，抽象成本高；本工具为 I/O 密集型短进程，Rust 的性能与确定性内存优势回报不成比例。除非后续对二进制体积、启动延迟有量化极致要求，否则不切换。

---

## 3. CLI 参数契约

### 3.1 调用示例

```bash
# SQL 类
dbcli --type mysql --host 127.0.0.1 --port 3306 --user root --pwd *** --database app --query "select now()"
dbcli --type pgsql --host 127.0.0.1 --port 5432 --user postgres --pwd *** --database app --query "select now()"

# Redis
dbcli --type redis --host 127.0.0.1 --port 6379 --pwd *** --db 0 --query "HGETALL user:1"

# SQLite（host/port/user/pwd 忽略）
dbcli --type sqlite --database ./app.db --query "select * from users limit 10"
```

### 3.2 参数表

| 参数 | 别名 | 必填 | 默认 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| `--type` | `-t` | 是 | — | `mysql` / `pgsql`（别名 `postgres`、`postgresql`） / `redis` / `sqlite` |
| `--host` | `-H` | 除 sqlite 外必填 | — | 主机名或 IP；sqlite 忽略 |
| `--port` | `-P` | 否 | 按 type 回填：3306 / 5432 / 6379 | 端口；sqlite 忽略 |
| `--user` | `-u` | 否 | Redis 为 `default` | 用户名；sqlite 忽略 |
| `--pwd` | — | 否 | — | 密码，**不推荐**；优先 env/file/stdin |
| `--pwd-file` | — | 否 | — | 从文件读取密码（去除末尾换行） |
| `--database` | `-d` | sqlite 必填 | — | MySQL / PostgreSQL 库名；SQLite 数据库文件路径 |
| `--db` | — | 否 | `0` | Redis 逻辑库编号 |
| `--query` | `-q` | 是 | — | SQL 类为 SQL；Redis 为命令字符串；仅允许读操作 |
| `--sql` | — | 否 | — | `--query` 的别名，不可与 `--query` 同时出现 |
| `--format` | — | 否 | `json` | `json` / `table` |
| `--max-rows` | — | 否 | `1000` | 结果行数上限，范围 **1–10000** |
| `--timeout` | — | 否 | `30` | 超时秒数，范围 **1–300** |
| `--read-only` | — | 否 | `true` | **始终启用**，仅为兼容旧调用保留；传 `false` 也不会放开写权限 |
| `--help` | `-h` | 否 | — | 输出帮助；stdout 非 TTY 时自动输出 JSON 版；退出码 0 |
| `--schema` | — | 否 | — | 输出机器可读的能力描述后退出；退出码 0 |

### 3.3 参数解析规则

- **先解析 `--type`，再回填 `--port` / `--user` 默认值**，不依赖 flag 库静态默认值（解析顺序不确定）。
- `--host` 对 `mysql` / `pgsql` / `redis` 必填；`sqlite` 不需要，忽略该参数。
- `--database` 对 `sqlite` 必填，作为数据库文件路径。
- `--sql` 与 `--query` 同时出现时报 `INVALID_ARGS`。
- 密码优先级：`--pwd` > `DBCLI_PWD` 环境变量 > `--pwd-file` > `--pwd -`（stdin）。
- `--help` / `--schema` 命中时**短路**，不校验其余必填参数，直接输出并退出 0。
- `--max-rows` / `--timeout` 超出范围立即返回 `INVALID_ARGS`（退出码 2），不建立连接。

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
  "version": "0.3.0",
  "description": "Universal database query CLI for AI agents. Supports MySQL, PostgreSQL, Redis, SQLite.",
  "usage": "dbcli --type <type> [--host <host>] [--port <port>] [--user <user>] [--pwd <pwd>] [--database <db>] --query <query>",
  "args": [
    {"name": "type", "alias": "-t", "required": true, "type": "enum", "enum": ["mysql", "pgsql", "redis", "sqlite"], "description": "Database type (postgres is accepted as alias of pgsql)"},
    {"name": "host", "alias": "-H", "required": false, "type": "string", "description": "Hostname or IP (required for mysql/pgsql/redis, ignored for sqlite)"},
    {"name": "port", "alias": "-P", "required": false, "type": "int", "default_by_type": {"mysql": 3306, "pgsql": 5432, "redis": 6379}, "description": "Port (not used for sqlite)"},
    {"name": "user", "alias": "-u", "required": false, "type": "string", "default_by_type": {"redis": "default"}, "description": "Username (not used for sqlite)"},
    {"name": "pwd", "required": false, "type": "string", "description": "Password. NOT RECOMMENDED. Prefer DBCLI_PWD env or --pwd-file or --pwd -"},
    {"name": "pwd-file", "required": false, "type": "string", "description": "Read password from file (trailing newline stripped)"},
    {"name": "database", "alias": "-d", "required": false, "type": "string", "description": "Database name (MySQL/PostgreSQL) or SQLite database file path (required for sqlite)"},
    {"name": "db", "required": false, "type": "int", "default": 0, "description": "Redis logical DB index"},
    {"name": "query", "alias": "-q", "required": true, "type": "string", "description": "SQL statement (mysql/pgsql/sqlite) or Redis read command (redis); must be read-only"},
    {"name": "sql", "required": false, "type": "string", "description": "Alias of --query"},
    {"name": "format", "required": false, "type": "enum", "enum": ["json", "table"], "default": "json", "description": "Output format"},
    {"name": "max-rows", "required": false, "type": "int", "default": 1000, "description": "Max rows to return (1-10000)"},
    {"name": "timeout", "required": false, "type": "int", "default": 30, "description": "Timeout in seconds (1-300)"},
    {"name": "read-only", "required": false, "type": "bool", "default": true, "description": "Always enforced (kept for compatibility); write statements return QUERY_DENIED with error.manual_sql"},
    {"name": "help", "alias": "-h", "required": false, "type": "bool", "default": false, "description": "Print help. JSON when stdout is not a TTY"},
    {"name": "schema", "required": false, "type": "bool", "default": false, "description": "Print machine-readable schema and exit"}
  ],
  "examples": [
    {"description": "MySQL: query current time", "cmd": "dbcli --type mysql --host 127.0.0.1 --port 3306 --user root --pwd $DBCLI_PWD --database app --query \"select now()\""},
    {"description": "PostgreSQL: query current time", "cmd": "dbcli --type pgsql --host 127.0.0.1 --port 5432 --user postgres --pwd $DBCLI_PWD --database app --query \"select now()\""},
    {"description": "Redis: read a hash", "cmd": "dbcli --type redis --host 127.0.0.1 --port 6379 --pwd $DBCLI_PWD --db 0 --query \"HGETALL user:1\""},
    {"description": "SQLite: query current time", "cmd": "dbcli --type sqlite --database ./app.db --query \"select datetime('now')\""}
  ],
  "output_schema": {
    "success_sql": {"ok": true, "type": "mysql", "columns": ["..."], "rows": [["..."]], "row_count": 1, "truncated": false, "elapsed_ms": 3},
    "success_redis": {"ok": true, "type": "redis", "result": "any", "truncated": false, "elapsed_ms": 1},
    "error": {"ok": false, "error": {"code": "CONN_REFUSED", "message": "...", "suggestion": "..."}},
    "write_denied": {"ok": false, "error": {"code": "QUERY_DENIED", "message": "...", "suggestion": "...", "manual_sql": "UPDATE ..."}}
  },
  "error_codes": ["INVALID_ARGS", "CONN_REFUSED", "CONN_TIMEOUT", "AUTH_FAILED", "QUERY_SYNTAX", "QUERY_DENIED", "QUERY_TIMEOUT", "ROW_LIMIT", "INTERNAL"],
  "exit_codes": {"0": "success", "1": "business error", "2": "invalid args"}
}
```

关键点：

- **`--help` 的 JSON 已包含 `output_schema` 和 `error_codes`**——Agent 读一次 help，就同时知道了「怎么调」「返回长什么样」「错了怎么认」。
- `write_denied` 样例明确告诉 Agent：写操作不会执行，应读取 `error.manual_sql` 并提示用户手动执行。

#### 3.4.3 文本版 `--help` 内容

即使人类友好的文本版，也按 Agent 能理解的方式组织，不写散文：

```
dbcli v0.3.0 — Universal database query CLI for AI agents

USAGE
  dbcli --type <type> [--host <host>] [--port <port>] [--user <user>] [--pwd <pwd>] [--database <db>] --query <query>

TYPES
  mysql     MySQL         default port 3306
  pgsql     PostgreSQL    default port 5432  (alias: postgres)
  redis     Redis         default port 6379
  sqlite    SQLite        file-based, no host/port; use --database <file>

ARGS
  -t, --type       enum     required   mysql | pgsql | redis | sqlite
  -H, --host       string   optional   required for mysql/pgsql/redis; ignored for sqlite
  -P, --port       int      optional   default per type (3306/5432/6379); ignored for sqlite
  -u, --user       string   optional   redis default: "default"; ignored for sqlite
      --pwd        string   optional   NOT RECOMMENDED; prefer DBCLI_PWD / --pwd-file / --pwd -
      --pwd-file   string   optional   read password from file
  -d, --database   string   optional   MySQL/PostgreSQL database name, or SQLite file path (required for sqlite)
      --db         int      optional   redis logical DB, default 0
  -q, --query      string   required   SQL (read-only) or Redis read command
      --sql        string   optional   alias of --query
      --format     enum     optional   json (default) | table
      --max-rows   int      optional   default 1000, max 10000
      --timeout    int      optional   seconds, default 30, max 300
      --read-only  bool     optional   always enforced; kept for compatibility
  -h, --help       bool     optional   print help (JSON when not a TTY)
      --schema     bool     optional   print machine-readable schema and exit

EXAMPLES
  MySQL:  dbcli -t mysql  -H 127.0.0.1 -P 3306 -u root     --pwd $DBCLI_PWD -d app -q "select now()"
  PgSQL:  dbcli -t pgsql  -H 127.0.0.1 -P 5432 -u postgres --pwd $DBCLI_PWD -d app -q "select now()"
  Redis:  dbcli -t redis  -H 127.0.0.1 -P 6379              --pwd $DBCLI_PWD --db 0 -q "HGETALL user:1"
  SQLite: dbcli -t sqlite --database ./app.db -q "select datetime('now')"

OUTPUT (default JSON)
  success (sql):   {"ok":true,"type":"mysql","columns":[...],"rows":[[...]],"row_count":1,"truncated":false,"elapsed_ms":3}
  success (redis): {"ok":true,"type":"redis","result":...,"truncated":false,"elapsed_ms":1}
  error:           {"ok":false,"error":{"code":"CONN_REFUSED","message":"...","suggestion":"..."}}
  write denied:    {"ok":false,"error":{"code":"QUERY_DENIED","message":"...","suggestion":"...","manual_sql":"UPDATE ..."}}
                   dbcli never executes writes; show manual_sql to the user instead.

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
  "version": "0.3.0",
  "types": ["mysql", "pgsql", "redis", "sqlite"],
  "args": [
    {"name": "type", "required": true, "enum": ["mysql", "pgsql", "redis", "sqlite"]},
    {"name": "host", "required": false},
    {"name": "database", "required": false},
    {"name": "query", "required": true}
  ],
  "output_format": "json",
  "error_codes": ["INVALID_ARGS", "CONN_REFUSED", "CONN_TIMEOUT", "AUTH_FAILED", "QUERY_SYNTAX", "QUERY_DENIED", "QUERY_TIMEOUT", "ROW_LIMIT", "INTERNAL"],
  "exit_codes": {"0": "success", "1": "business error", "2": "invalid args"}
}
```

实际输出中 `args` 会包含完整字段（`alias` / `type` / `enum` / `default` / `default_by_type` / `description`），与 `--help` 同源。

---

## 4. 输出契约（Agent 友好）

### 4.1 原则

- **默认 JSON**，结构在同一主版本内稳定。
- 人类表格仅在 `--format table` 时输出，不进入默认路径。
- 成功与失败使用统一 envelope（`ok` 字段区分）。
- 字段名统一 `snake_case`。

### 4.2 成功（SQL 类）

适用于 `mysql` / `pgsql` / `sqlite`：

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

- `NULL` 输出为 JSON `null`；`[]byte` 转字符串；时间统一格式化为 `YYYY-MM-DD HH:MM:SS`。
- `row_count` 为实际返回行数；`truncated=true` 表示还有更多行未返回。
- `elapsed_ms` 包含建连与执行的总耗时。

### 4.3 成功（Redis）

Redis 返回值形态异构（string / array / integer / null），**不套 columns/rows**，原样放入 `result`：

```json
{
  "ok": true,
  "type": "redis",
  "result": {"field1": "v1", "field2": "v2"},
  "truncated": false,
  "elapsed_ms": 1
}
```

- `HGETALL` 的平铺数组会转换为对象。
- 数组型结果超过 `--max-rows` 时截断，`truncated=true`；`HGETALL` 以 field/value 对计数。
- 其余类型与 Redis 协议返回一致，Agent 按命令语义解析。

### 4.4 写操作被拒绝（关键流程）

写语句**不会建立连接、不会执行**。返回 `QUERY_DENIED`，并附带原语句 `manual_sql`：

```json
{
  "ok": false,
  "error": {
    "code": "QUERY_DENIED",
    "message": "statement UPDATE is not allowed in read-only mode (allowed: SELECT, SHOW, DESCRIBE, EXPLAIN, WITH)",
    "suggestion": "dbcli 为只读工具，已阻止修改数据；请将 error.manual_sql 交给用户手动执行",
    "manual_sql": "UPDATE users SET name = 'x' WHERE id = 1"
  }
}
```

Agent 行为约定：

1. 不要重试该语句或尝试绕过只读限制；
2. 将 `manual_sql` 展示给用户，由用户自行在数据库客户端执行；
3. 如需确认影响范围，可先执行对应的 `SELECT` 查询。

### 4.5 失败（统一结构）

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

### 4.6 错误码表

| code | 含义 | 典型触发 |
| :--- | :--- | :--- |
| `INVALID_ARGS` | 参数缺失/非法 | type 不认识、`--sql` 与 `--query` 同现、行数/超时越界、sqlite 缺 `--database` |
| `CONN_REFUSED` | 连接被拒 | 端口未监听、域名解析失败 |
| `CONN_TIMEOUT` | 连接超时 | 网络不通 / 防火墙 |
| `AUTH_FAILED` | 认证失败 | 用户名密码错误 |
| `QUERY_SYNTAX` | 查询语法错误 | SQL 解析失败、表/列不存在、Redis 未知命令 |
| `QUERY_DENIED` | 写操作被拒 / 权限不足 | 写语句、只读会话拒绝、账号无权限 |
| `QUERY_TIMEOUT` | 查询超时 | 超过 `--timeout`、SQLite busy/locked |
| `ROW_LIMIT` | 结果被截断 | 超过 `--max-rows`（`ok` 仍为 `true`，`truncated: true`，不是错误） |
| `INTERNAL` | 兜底 | 未分类错误 |

### 4.7 退出码

| 退出码 | 含义 |
| :--- | :--- |
| `0` | 成功（含 `ROW_LIMIT` 截断、`--help`、`--schema`） |
| `1` | 业务错误（连接、查询、权限、写操作被拒等） |
| `2` | 参数错误（`INVALID_ARGS`） |

Agent 可据退出码做粗粒度分流，再读 JSON `error.code` 做精细处理。

---

## 5. 只读与安全边界

Agent 场景下 CLI 输入视为不可信。`dbcli` **始终只读**，没有绕过开关。

### 5.1 强制只读

- 无论是否传 `--read-only`，也无论传 `--read-only=false`，配置层始终将 `ReadOnly` 置为 `true`。
- 写语句在**连接数据库之前**被拒绝，避免任何副作用与连接开销。
- 拒绝时返回 `QUERY_DENIED` + `error.manual_sql`。

### 5.2 SQL 只读白名单

首关键字仅允许：`SELECT`、`SHOW`、`DESCRIBE`/`DESC`、`EXPLAIN`、`WITH`。

在首关键字判断之外，还会：

| 规则 | 说明 |
| :--- | :--- |
| 多语句 | 查询中只要含 `;` 即拒绝（防止 `select 1; drop table t`） |
| `WITH` 语句体 | 扫描 `INSERT/UPDATE/DELETE/MERGE/REPLACE/CREATE/DROP/ALTER/TRUNCATE/GRANT/REVOKE/CALL/SET/LOCK/COPY/VACUUM/REINDEX/ATTACH/DETACH/EXECUTE/EXEC` |
| `EXPLAIN` 语句体 | 同样扫描上述写关键字（防止 `EXPLAIN ANALYZE DELETE ...` 实际执行写入） |
| 加锁读 | 拒绝 `FOR UPDATE`、`FOR SHARE`、`LOCK IN SHARE MODE`，避免长时间持锁/死锁 |
| 导出文件 | 拒绝 `SELECT ... INTO OUTFILE` / `INTO DUMPFILE` |

> 关键字规则为“尽力而为”，可能误判/漏判；因此各后端还叠加会话级只读（见 5.4）。

### 5.3 Redis 只读白名单

允许的读命令（大小写不敏感）：

- 字符串：`GET`、`MGET`、`STRLEN`、`GETRANGE`
- 通用：`EXISTS`、`TYPE`、`TTL`、`PTTL`、`SCAN`、`RANDOMKEY`、`DBSIZE`、`PING`、`ECHO`、`INFO`、`TIME`、`MEMORY`
- Hash：`HGET`、`HMGET`、`HGETALL`、`HKEYS`、`HVALS`、`HLEN`、`HEXISTS`、`HSCAN`
- List：`LLEN`、`LRANGE`、`LINDEX`
- Set：`SMEMBERS`、`SISMEMBER`、`SCARD`、`SSCAN`
- ZSet：`ZRANGE`、`ZREVRANGE`、`ZRANGEBYSCORE`、`ZSCORE`、`ZCARD`、`ZCOUNT`、`ZSCAN`
- Stream：`XLEN`、`XRANGE`、`XREVRANGE`

明确拒绝：`SET`、`DEL`、`HSET`、`LPUSH`、`SADD`、`FLUSHALL`、`EVAL`、`CONFIG` 等所有写/管理命令，以及 `KEYS`（大 keyspace 下 CPU 风险高，请用 `SCAN`）。

### 5.4 会话级第二道防线

| 类型 | 措施 |
| :--- | :--- |
| MySQL | `SET SESSION TRANSACTION READ ONLY`；`SET SESSION sql_select_limit = max-rows+1`；`SET SESSION MAX_EXECUTION_TIME = timeout_ms`（不支持的变量忽略） |
| PostgreSQL | `SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY`；`SET statement_timeout = timeout_ms` |
| SQLite | `PRAGMA query_only = ON`；`PRAGMA busy_timeout = timeout_ms`；只读模式不创建新文件 |
| Redis | 命令白名单；RESP2；数组结果截断 |

SQL 后端统一 `SetMaxOpenConns(1)` / `SetMaxIdleConns(1)`，确保会话级设置作用于执行查询的连接。

### 5.5 防失控：行数与超时

| 控制项 | 默认 | 上限 | 实现 |
| :--- | :--- | :--- | :--- |
| `--max-rows` | 1000 | 10000 | 读取到上限即停止；MySQL 额外用 `sql_select_limit` 服务端限制；Redis 数组截断 |
| `--timeout` | 30s | 300s | `context.WithTimeout` + 驱动连接/读写超时 + 服务端 `statement_timeout` / `MAX_EXECUTION_TIME` |

- 超过 `--max-rows`：`ok=true`、`truncated=true`、退出码 0。
- 超时：`QUERY_TIMEOUT`（执行阶段）或 `CONN_TIMEOUT`（建连阶段），退出码 1。
- SQLite 额外设置 `busy_timeout`，数据库被占用时最多等待超时时间，避免无限阻塞。

### 5.6 密码传递

优先级：`--pwd` > `DBCLI_PWD` > `--pwd-file` > `--pwd -`（stdin）。

```bash
export DBCLI_PWD='secret'
dbcli -t mysql -H 127.0.0.1 -u root -d app -q "select 1"

echo 'secret' | dbcli -t mysql -H 127.0.0.1 -u root -d app -q "select 1" --pwd -
```

`--pwd` 会进入 shell history / 进程列表，生产环境不推荐。

### 5.7 输入校验

- `--type` 枚举校验（含 `postgres` / `postgresql` 别名归一为 `pgsql`）。
- `--port` 范围 1–65535（sqlite 忽略）。
- `--db` 非负。
- `--max-rows` 1–10000；`--timeout` 1–300。
- `--format` 仅 `json` / `table`。
- sqlite 的 `--database` 必须存在且可访问（只读模式不自动建库）。
- 非法输入一律 `INVALID_ARGS`，退出码 2。

---

## 6. 读取表结构

只读模式下可以查询表结构，各数据库方式如下。

### 6.1 MySQL

```bash
dbcli -t mysql -H 127.0.0.1 -u root -d app -q "show tables"
dbcli -t mysql ... -q "describe users"
dbcli -t mysql ... -q "show full columns from users"
dbcli -t mysql ... -q "show create table users"
dbcli -t mysql ... -q "show index from users"
```

### 6.2 PostgreSQL

PG 没有 `DESCRIBE`，请使用系统表 SELECT：

```bash
dbcli -t pgsql ... -q "select column_name, data_type, is_nullable, column_default
  from information_schema.columns
  where table_schema='public' and table_name='users'
  order by ordinal_position"

dbcli -t pgsql ... -q "select indexname, indexdef from pg_indexes where tablename='users'"
```

### 6.3 SQLite

`PRAGMA table_info(...)` 首关键字不在白名单中，会被拒绝；请使用等价的表值函数：

```bash
dbcli -t sqlite -d ./app.db -q "select name, type, [notnull], dflt_value, pk from pragma_table_info('users')"
dbcli -t sqlite -d ./app.db -q "select * from pragma_index_list('users')"
dbcli -t sqlite -d ./app.db -q "select * from pragma_index_info('idx_users_name')"
dbcli -t sqlite -d ./app.db -q "select * from pragma_foreign_key_list('users')"
dbcli -t sqlite -d ./app.db -q "select name, type, sql from sqlite_master where type in ('table','index','view')"
dbcli -t sqlite -d ./app.db -q "select sql from sqlite_master where type='table' and name='users'"
```

示例输出：

```json
{"ok":true,"type":"sqlite","columns":["name","type","notnull","dflt_value","pk"],
 "rows":[["id","INTEGER",0,null,1],["name","TEXT",1,null,0],["age","INT",0,"0",0]],
 "row_count":3,"truncated":false,"elapsed_ms":2}
```

### 6.4 Redis

无表结构概念，可用：

```bash
dbcli -t redis ... -q "TYPE key"
dbcli -t redis ... -q "SCAN 0 MATCH user:* COUNT 100"
```

---

## 7. 代码架构

### 7.1 目录结构

```
.
├── main.go
├── cmd/
│   ├── root.go            # 参数解析、校验、强制只读、按 type 分发
│   └── help.go            # --help / --schema 输出（TTY 分流）
├── internal/
│   ├── config/
│   │   └── config.go      # 参数 → 规范化 Config；上限常量
│   ├── driver/
│   │   ├── driver.go      # Driver 接口 + Result + CLIError
│   │   ├── mysql.go
│   │   ├── postgres.go
│   │   ├── redis.go
│   │   └── sqlite.go
│   ├── output/
│   │   ├── json.go
│   │   └── table.go
│   └── guard/
│       └── readonly.go    # SQL / Redis 只读白名单
├── db-cli.md
├── README.md
├── Makefile
└── go.mod
```

### 7.2 统一驱动接口

```go
type Driver interface {
    Open(ctx context.Context, cfg config.Config) error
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
- MySQL、PostgreSQL、SQLite 共享 `scanRows(*sql.Rows, maxRows int)`：用 `rows.Columns()` 取列名，`rows.Scan` 到 `[]any`，处理 `NULL`（`*any`）、`[]byte`→`string`、`time.Time`→文本。
- SQLite 使用 `modernc.org/sqlite`，纯 Go，无 CGO。
- Redis 独立实现 `Exec`，结果放入 `Result.Raw`，数组按 `maxRows` 截断。

### 7.3 错误映射

```go
type CLIError struct {
    Code       string `json:"code"`
    Message    string `json:"message"`
    Suggestion string `json:"suggestion"`
    ManualSQL  string `json:"manual_sql,omitempty"`
}
```

- 驱动层返回带 `code` 的错误；`cmd` 层统一捕获并输出 envelope。
- 写操作由 `guard` 产生 `QUERY_DENIED`，设置 `ManualSQL` 为原查询。
- 退出码映射：`INVALID_ARGS → 2`，其余错误 → `1`，成功 → `0`。

### 7.4 TTY 检测

使用 `os.Stdout.Stat()` 判断 `ModeCharDevice`，仅影响 `--help` 的默认输出格式；查询结果**始终** JSON，除非显式 `--format table`。

### 7.5 异常保护与资源释放

- **结果集**：MySQL / PostgreSQL / SQLite 的 `Exec` 均 `defer rows.Close()`，成功、报错、截断、panic 任一路径都会释放结果集。
- **驱动 panic**：四个驱动的 `Exec` 都通过 `defer recover()` 将意外 panic 转为 `INTERNAL` 结构化错误，避免 Agent 进程直接崩溃。
- **顶层兜底**：`cmd.Run` 再 `defer recover()` 一次，覆盖参数解析、只读守卫、输出阶段的异常，并返回退出码 1。
- **连接**：`Open` 成功后 `defer d.Close()`；`Open` 内部用 `ready` 标记，Ping / 会话加固 / PRAGMA 任一步失败或 panic 都会关闭已创建的连接池或 Redis 客户端。
- **退出顺序**：`main` 只在 `Run` 返回后调用 `os.Exit`，保证所有 `defer` 已执行，连接先于进程退出被关闭。

---

## 8. 测试

```bash
go test ./... -count=1
```

覆盖范围：

| 包 | 用例 |
| :--- | :--- |
| `internal/config` | sqlite 规范化、host/database 规则、端口默认值、行数/超时上限、`--sql` 冲突 |
| `internal/driver` | SQLite CRUD/NULL/BLOB/截断、只读 `PRAGMA query_only`、打开错误；Redis 命令解析与结果截断 |
| `internal/guard` | SQL 白名单、`WITH`/`EXPLAIN` 写操作、加锁读、多语句；Redis 读命令与 `KEYS` 拒绝 |
| `cmd` | `--help`/`--schema`、SQLite 端到端、始终只读、`manual_sql`、退出码与错误码 |

CLI 端到端测试通过驱动直接写入 fixture（测试代码内部），CLI 本身只执行 SELECT，确保“只读”行为被真实覆盖。

---

## 9. 实施阶段与状态

| 阶段 | 内容 | 状态 |
| :--- | :--- | :--- |
| **P0 骨架** | 参数解析、Config 规范化、错误码、JSON envelope、`--help` TTY 分流 | 已完成 |
| **P1 MySQL** | mysql 驱动、共享 `scanRows` | 已完成 |
| **P2 PostgreSQL** | pgx 驱动、复用 SQL 逻辑 | 已完成 |
| **P3 Redis** | go-redis、`Result.Raw`、RESP2、结果截断 | 已完成 |
| **P4 SQLite** | `modernc.org/sqlite`、文件路径、`query_only`、`busy_timeout` | 已完成 |
| **P5 Agent 友好** | `--schema`、错误 suggestion、退出码、`--format table` | 已完成 |
| **P6 强制只读** | 始终只读、`manual_sql`、`WITH`/`EXPLAIN`/加锁读加固 | 已完成 |
| **P7 防失控** | 行数/超时硬上限、会话级只读与超时 | 已完成 |
| **P8 分发** | Makefile 交叉编译、GitHub Actions CI | 已完成 |

---

## 10. 风险与坑点

| 风险 | 说明 | 应对 |
| :--- | :--- | :--- |
| 关键字规则误判/漏判 | 简单规则无法覆盖所有 SQL 语法（如函数内写操作） | 会话级只读兜底；文档明确“尽力而为”；高风险环境使用只读账号 |
| `EXPLAIN ANALYZE` 执行写入 | PostgreSQL 的 `EXPLAIN ANALYZE` 会真正执行语句 | 对 `EXPLAIN` 与 `WITH` 语句体做写关键字扫描 |
| 加锁读导致死锁 | `SELECT ... FOR UPDATE` 长时间持锁 | 白名单拒绝所有加锁读 |
| MySQL 会话变量兼容性 | `MAX_EXECUTION_TIME` 在 MariaDB 不存在 | 设置失败即忽略；`--timeout` 仍通过 context 与读写超时生效 |
| 服务端行数限制差异 | PostgreSQL 无 `sql_select_limit` | 客户端读取到上限即停止并关闭结果集 |
| Redis 大 key | 单次 `GET` 可能返回巨大字符串 | 仅对数组结果做行数截断；超大单值需用户自行控制查询 |
| SQLite 文件被创建 | 只读模式打开不存在的路径可能生成空库 | 打开前 `os.Stat` 校验，不存在直接 `INVALID_ARGS` |
| `--help` 格式不一致 | TTY 与非 TTY 输出不同 | 文档明确分流规则；`--format` 可强制覆盖 |
| 密码泄露 | `--pwd` 进入 shell history / `ps` | 优先 env/file/stdin，`--pwd` 标注不推荐 |
| 大结果集 | 一次查询返回海量数据 | `--max-rows` 截断 + `truncated`；上限 10000 |
| 长查询占用 CPU | 复杂查询或全表扫描 | `--timeout` 上限 300s；服务端 statement timeout |

---

## 11. 验收清单

- [x] `dbcli --help` 在 TTY 下输出文本帮助，退出码 0。
- [x] `dbcli --help` 在非 TTY（管道/子进程）下输出 JSON 帮助，含 `args` / `examples` / `output_schema` / `error_codes` / `exit_codes`，退出码 0。
- [x] Agent 仅凭 `dbcli --help` 的 JSON 输出即可构造一次成功的 `select now()` 调用。
- [x] `dbcli --type mysql --host ... --query "select now()"` 返回 4.2 结构 JSON，退出码 0。
- [x] `dbcli --type pgsql --host ... --query "select now()"` 同上。
- [x] `dbcli --type redis --host ... --query "PING"` 返回 4.3 结构 JSON，退出码 0。
- [x] `dbcli --type sqlite --database ... --query "select 1"` 返回 4.2 结构 JSON，退出码 0。
- [x] `--type` 非法返回 `INVALID_ARGS`，退出码 2。
- [x] 连接失败返回 `CONN_REFUSED` 且含 suggestion（文案使用 `--host`）。
- [x] 写操作（SQL 写语句、Redis 写命令）返回 `QUERY_DENIED`，且 `error.manual_sql` 为原语句，退出码 1。
- [x] 传 `--read-only=false` 仍无法执行写操作，数据库数据不变。
- [x] 超过 `--max-rows` 时 `truncated: true`，退出码 0；Redis 数组结果同样截断。
- [x] `--max-rows` > 10000 或 `--timeout` > 300 返回 `INVALID_ARGS`，退出码 2。
- [x] `--schema` 输出可被 Agent 解析的能力描述。
- [x] 只读模式打开不存在的 SQLite 文件返回 `INVALID_ARGS`，且不创建文件。
- [x] 查询执行中的 panic 被转换为 `INTERNAL`，且结果集与连接在返回前关闭。
- [x] 单元测试与 CLI 端到端测试全部通过。
- [x] Linux / macOS / Windows 三平台交叉编译通过。

---

## 12. 后续可选演进（非本期）

- 为 SQLite 放行结构相关只读 PRAGMA（`table_info`、`index_list`、`foreign_key_list` 等），同时继续拒绝 `PRAGMA ... = ...`。
- 增加 `--output-file` 支持大结果落盘。
- 增加 `--dry-run` 仅校验参数与只读规则，不建立连接。
- 增加连接测试子命令 `dbcli ping`。
- `--help` 增加 `--format md` 输出 Markdown 版，便于粘贴到 Agent prompt。
- 视需求评估是否引入 MCP Server 模式（当前明确不做）。

---

## 13. 版本历史

| 版本 | 变更 |
| :--- | :--- |
| v0.2 | 初版方案；MySQL / PostgreSQL / Redis；`--addr` 统一为 `--host`；设计 `--help` 分流 |
| v0.3 | 新增 SQLite；只读改为强制；新增 `error.manual_sql`；新增行数/超时上限与会话级只读；Redis 结果截断 |
