# ledger-agent

一个用 Go 编写的单人自托管个人记账 Agent。目标是在手机上输入一句“午饭牛肉面 28，微信付的”，确认后安全入账，并能用自然语言查询消费。

详细产品边界见 [docs/product-scope.md](docs/product-scope.md)。

> 当前进度：手机端已接入智能记账输入与模型故障手动兜底。模型客户端、只读工具调度、有限轮次 Agent Loop、`propose_transaction` 写提议、默认值、缺字段追问、会话消息与澄清草稿持久化均已接通，并支持 `query_spending` 按周期和支出分类查询确定性统计；模型只生成待确认草稿，不会直接入账，模型不可用时仍可手动记账并确认或取消已有草稿。

## 一条命令启动

前置条件：已安装带 Compose v2 的 Docker，并确保本机 `8080` 和 `5432` 端口空闲。无需创建环境变量文件，应用使用镜像内的 `configs/dev/compose.yaml`。

```bash
docker compose up --build --detach --wait
```

该命令会构建 Go 镜像，启动 PostgreSQL，等待数据库健康，启动应用并自动执行迁移，最后等待应用健康检查通过。首次构建需要下载 Go 模块、Docker 基础镜像和 PostgreSQL 镜像。

首次启动后创建本地登录账号及默认分类、支付方式和手动记账会话：

```bash
docker compose exec app /usr/local/bin/ledger-bootstrap \
  -config /app/configs/dev/compose.yaml -username admin -password '请替换为至少8位密码'
```

浏览器打开 `http://127.0.0.1:8080/` 即可进入手机适配的手动记账页面。

Docker 构建容器不会继承宿主机的 `go env`。镜像构建默认通过 `https://goproxy.cn,direct` 下载 Go 模块，并为模块与编译缓存使用 BuildKit cache mount。需要切换代理时可在构建时覆盖，例如：

```bash
GOPROXY=https://proxy.golang.org,direct docker compose build
```

验证：

```bash
curl --fail --silent --show-error http://127.0.0.1:8080/healthz
```

预期输出：

```json
{"status":"ok","version":"dev","checks":{"database":"ok"}}
```

停止服务但保留数据：

```bash
docker compose down
```

停止并删除本地数据库卷：`docker compose down --volumes`。这会删除所有本地数据。

## 配置

应用配置只从 YAML 文件读取，按 `dev`、`test`、`prod` 三套环境存放在 `configs/` 下。程序通过 `-config` 指定文件，默认读取当前目录下的 `configs/dev/config.yaml`。

| 文件 | 环境 | 用途 |
| --- | --- | --- |
| `configs/dev/config.yaml` | `development` | 本机直接运行 Go 二进制；HTTP `:8080`，PostgreSQL `127.0.0.1:5432` |
| `configs/dev/compose.yaml` | `development` | Docker Compose 开发环境；其余参数与开发配置一致，数据库主机为服务名 `postgres` |
| `configs/test/config.yaml` | `test` | 独立测试环境；HTTP `:8081`，PostgreSQL `127.0.0.1:5433`，数据库名 `ledger_test`，避免与开发数据混用 |
| `configs/prod/config.yaml` | `production` | 生产模板；JSON 日志、Gin release 模式、较大连接池与 `ssl_mode: require`，部署前必须替换主机和密码占位符 |

`internal/config` 读取单个 YAML 文档，拒绝未知字段和多个文档，再校验全部配置；配置不合法时拒绝启动。

```yaml
environment: development
log_level: info
timezone: Asia/Shanghai

http:
  addr: ":8080"
  read_header_timeout: 5s
  read_timeout: 15s
  write_timeout: 30s
  idle_timeout: 60s

database:
  host: 127.0.0.1
  port: 5432
  user: ledger
  password: ledger_local_password
  name: ledger
  ssl_mode: disable
  max_connections: 8
  connect_timeout: 30s
  health_timeout: 2s

shutdown_timeout: 10s

auth:
  session_ttl: 168h
  cookie_secure: false
  cookie_same_site: lax

llm:
  provider: deepseek
  base_url: https://api.deepseek.com
  api_key: REPLACE_WITH_DEEPSEEK_API_KEY
  model: deepseek-chat
  request_timeout: 30s
  max_response_bytes: 1048576
```

| 配置项 | 说明 |
| --- | --- |
| `environment` | `development`、`test` 或 `production`；生产使用 JSON 日志和 Gin release 模式 |
| `log_level` | `debug`、`info`、`warn`、`error` |
| `timezone` | 业务日期、周、月边界使用的 IANA 时区 |
| `http.addr` | HTTP 监听地址 |
| `http.read_header_timeout`、`read_timeout`、`write_timeout`、`idle_timeout` | HTTP 服务超时，必须为正时长 |
| `database.host`、`port`、`user`、`password`、`name` | PostgreSQL 连接信息；密码不能为空 |
| `database.ssl_mode` | `disable`、`allow`、`prefer`、`require`、`verify-ca` 或 `verify-full` |
| `database.max_connections` | 连接池最大连接数，范围 1–100 |
| `database.connect_timeout` | 启动时等待数据库可用的上限 |
| `database.health_timeout` | 每次就绪探针的查询上限 |
| `shutdown_timeout` | SIGINT/SIGTERM 后优雅退出上限 |
| `auth.session_ttl` | 登录会话有效期 |
| `auth.cookie_secure` | 会话 Cookie 是否仅通过 HTTPS 发送；生产必须为 `true` |
| `auth.cookie_same_site` | Cookie SameSite：`lax`、`strict` 或 `none` |
| `llm.provider` | 模型供应商标识，只允许 `fake` 或 `deepseek`；生产环境禁止使用 `fake` |
| `llm.base_url` | DeepSeek 兼容接口的基础地址；`deepseek` 模式必须是绝对 HTTP 或 HTTPS URL |
| `llm.api_key` | DeepSeek API Key；`deepseek` 模式不能为空，真实密钥不得提交到仓库 |
| `llm.model` | 默认模型名，不能为空 |
| `llm.request_timeout` | 单次模型调用超时，必须为正时长 |
| `llm.max_response_bytes` | 单次模型响应体大小上限，允许范围 1024 到 67108864 字节 |

`dev` 配置只保存本地开发凭据，Compose 数据库服务使用同一组本地值。`test` 使用独立端口和数据库名，防止与开发数据混用。`prod/config.yaml` 中的 `database.internal`、`ledger_app`、`REPLACE_WITH_PRODUCTION_SECRET` 都是部署前必须替换的占位符；真实生产配置应放在仓库外或 `.gitignore` 覆盖的 `configs/prod/*.local.yaml`、`configs/prod/*.secret.yaml`。部署时还应限制数据库网络暴露，并按实际 TLS 终止方式设置 `database.ssl_mode`。

开发、测试、生产和 Compose 模板默认使用 `provider: deepseek`，其中的 `REPLACE_WITH_DEEPSEEK_API_KEY` 必须在调用真实模型前替换。需要完全离线开发时可显式改为 `provider: fake` 并清空 `api_key`；生产环境仍禁止 fake。配置加载阶段会拒绝未知 provider、非正数 `request_timeout`、越界 `max_response_bytes`、缺少 Key 或 URL 非法的 DeepSeek 配置，以及生产环境使用 `fake` 的组合。

应用组合根 `cmd/server/main.go` 通过 `newModelClient` 根据 `llm.provider` 构造 `deepseek.Client` 或 `fake.Client`，再以 `llm.Client` 接口注入 `service.AgentService`。组合根同时注册 `propose_transaction` 与 `query_spending`，构造交易提议归一化服务、持久化提议服务与只读工具调度器，并通过 `WithProposalSupport` 和 `WithSpendingQuerySupport` 注入 AgentService。未获得真实 API Key 时不影响登录、手动记账、查账和更正。

Agent 当前能力：

- `AgentService.Run`：有限轮次执行模型调用，只读工具通过 `Dispatcher`，写提议通过应用层路由，不交给只读 Dispatcher。
- `AgentService.ContinueConversation`：加载最近 20 条完整会话消息和活动澄清草稿，幂等保存用户消息，成功运行后持久化 Assistant、Tool Calls、Tool 结果与最终回复。
- `propose_transaction`：模型只传业务 code 和金额字符串；后端解析当前用户分类与支付方式，应用默认值。缺金额时返回 `needs_clarification` 并保存 `conversation_drafts`，不创建 `pending_actions`。日期处理区分三种情况：未提日期时默认当前业务时间；可确定换算时传带时区 RFC3339 `occurred_at`；提到“上周”“月底”等模糊日期时改传 `date_text`，后端保存歧义并追问具体日期，后续补充金额不会丢失该追问。信息完整时只创建待确认动作，不写 `ledger_entries`。
- `query_spending`：只读工具，支持 `today`、`yesterday`、`this_week`、`last_week`、`this_month`、`last_month` 六个自然周期和可选支出分类 `category_code`。模型只提交周期与分类枚举，后端按用户业务时区解析边界并注入当前登录用户，直接调用 `LedgerService.QuerySpending` 复用现有分类聚合；退款、冲正和替换流水按带符号净额抵消。结果返回整数分、格式化金额、笔数、分类明细和周期起止时间，不写任何账本或待确认记录。
- 多轮追问可跨请求、跨进程恢复：用户补充金额后合并已有草稿，字段完整时在一个事务中完成草稿并创建唯一待确认动作。
- 当前仅提供服务层会话入口，尚未新增公开聊天 HTTP API 或手机聊天页面。

## 手机页面与独立测试环境

页面资源通过 Go `embed` 打包，无 Node 构建、无外部 CDN、无模型依赖。页面包含登录、支出/收入手动表单、待确认卡片、流水列表、删除、修改、分类与周期报表。

测试环境使用独立服务名、数据卷和端口：

```bash
docker compose -f compose.test.yaml up --build --detach --wait
docker compose -f compose.test.yaml exec app /usr/local/bin/ledger-bootstrap \
  -config /app/configs/test/compose.yaml -username testuser -password 'TestPass123!'
```

- 电脑访问：`http://127.0.0.1:8081/`。
- 同一局域网或私有网络中的手机访问：`http://电脑局域网IP:8081/`。
- 停止测试环境：`docker compose -f compose.test.yaml down`；删除测试数据卷加 `--volumes`。
- 测试配置的 Cookie 为 `secure: false`，仅用于本机或可信私有网络上的 HTTP 验收，不应直接暴露公网或保存真实敏感账目。生产环境应启用 HTTPS 与 `cookie_secure: true`。

## 启动时发生什么

1. 读取并严格解析 `-config` 指向的 YAML，校验字段、类型和边界；不合法直接退出。
2. 建立 PostgreSQL 连接池，在 `database.connect_timeout` 内重试连接。
3. 取得 PostgreSQL advisory lock，按版本执行尚未应用的嵌入式 SQL 迁移，每个迁移各自在事务中提交。
4. 记录迁移版本并开始监听 HTTP；收到退出信号后停止接收新请求并优雅关闭连接池。

已应用迁移的校验和记录在 `schema_migrations`。修改一个已经应用的旧迁移会导致启动失败并提示校验和不一致；结构变化应新增迁移文件。

### 当前迁移

`000001_create_core_schema.up.sql` 建立核心表及约束，并由同名 `.down.sql` 负责回滚：

- `users`：用户名唯一，密码哈希非空。
- `payment_methods`：同一用户下 code 唯一，别名使用 PostgreSQL 数组，每个用户最多一个默认支付方式。
- `categories`：区分收入和支出类型，同一用户、类型下 code 唯一。
- `ledger_entries`：金额使用带符号整数分，支出必须为负、收入必须为正；通过复合外键确保流水、分类、支付方式、冲正原记录及待确认动作属于同一用户；同一动作的 entry_no 唯一；每条原记录最多被冲正一次；备注有长度上限。
- `conversations`、`messages`、`pending_actions`：保存会话、消息与待确认动作；同一会话通过部分唯一索引限制最多一个 pending 动作。

`000002_enforce_ledger_immutability.up.sql` 在 `ledger_entries` 上增加数据库触发器，拒绝对已入账流水执行 `UPDATE`、`DELETE` 或 `TRUNCATE`。更正必须新增冲正流水，不能覆盖原记录；对应 down 迁移移除两个触发器和触发器函数。

`000003_create_user_sessions.up.sql` 新增服务端登录会话表。`000004_agent_conversation_context.up.sql` 为 `messages` 增加 `tool_calls`、`tool_call_id` 和 `sequence`，并新增保存缺字段交易的 `conversation_drafts` 表。`000005_remove_conversation_context_foreign_keys.up.sql` 移除本次会话上下文表涉及的 3 个数据库外键；消息和草稿的会话存在性、用户归属改为在写事务中锁定会话并校验，避免依赖数据库外键。

每个迁移必须同时提供 `.up.sql` 和 `.down.sql`；缺少任一文件时应用拒绝启动。迁移校验和只基于 up SQL，已应用的 up 迁移不可修改。

### 升级与回滚迁移

服务启动时会自动执行全部待应用迁移。需要手工回滚时先停止应用，再执行迁移命令。以下命令默认读取 `configs/dev/config.yaml`：

```bash
make migrate-up
make migrate-down
```

等价于：

```bash
go run ./cmd/migrate -config configs/dev/config.yaml -direction up
go run ./cmd/migrate -config configs/dev/config.yaml -direction down -steps 1
```

`down` 按版本从高到低回滚最近一个迁移；每个 down SQL 与删除对应 `schema_migrations` 记录在同一个事务中完成。回滚最后一个迁移后 `schema_migrations` 保留为空表，业务表全部删除。再次执行 `up` 可重新建表。

## 金额与时区工具

- `internal/money`：`ParseAmount` 将正的人民币金额字符串精确解析为整数分，只接受普通十进制、最多两位小数并检查 int64 溢出；拒绝零、负数、千分位、货币符号、科学计数法和超过两位小数。`FormatAmount` 将带符号整数分格式化回固定两位小数，支持 `math.MinInt64` 边界。
- `internal/biztime`：按配置的 IANA 时区计算半开区间 `[Start, End)`。支持自然日、周一到周日的自然周、自然月，以及 `today`、`yesterday`、`this_week`、`last_week`、`this_month`、`last_month` 六个命名周期。跨 UTC 日期、跨年、月末等边界由传入的参考时刻和业务时区共同决定。

本阶段按明确要求保留金额与时区两组单元测试：

```bash
make test-domain
# 等价于
go test -race ./internal/money ./internal/biztime
```

PostgreSQL 验收测试位于 `internal/dao/*_acceptance_test.go`，覆盖并发确认、失败回滚、状态机、不可变流水、删除冲正、修改替换、跨月报表和分类筛选。先确保 Compose 的 PostgreSQL 正在运行，再执行：

```bash
make test-ledger
# 等价于连接 configs/dev/config.yaml 对应的本地数据库运行 ./internal/dao 验收测试
```

## 端点

- `GET /livez`：进程存活检查，不访问数据库。
- `GET /healthz`：就绪健康检查，执行带超时的数据库 `Ping`。数据库不可用时返回 HTTP 503，不向客户端暴露内部错误。

### 手动记账与确认

业务 API 均使用 JSON，并遵循 [API 业务码与统一响应约定](docs/api-conventions.md)：HTTP 状态码统一为 200，成功为 `code = 0`，失败根据业务码判断。除登录外，`/api/v1` 业务接口都要求有效的 HttpOnly `ledger_session` Cookie；当前用户来自服务端会话，不能通过请求体伪造 `user_id`。`conversation_id`、`category_id`、`payment_method_id` 必须是当前用户已有的 UUID。

认证接口：

- `POST /api/v1/auth/login`：`{"username":"...","password":"..."}`，成功后设置会话 Cookie。
- `POST /api/v1/auth/logout`：撤销当前会话并清除 Cookie。
- `GET /api/v1/auth/me`：返回当前用户。
- `GET /api/v1/meta`：返回当前用户、默认手动记账会话、支付方式和分类，供手机页面使用。

- `POST /api/v1/actions/manual`：手动新增收入或支出草稿，成功响应 `data` 为状态 `pending` 的动作，不写流水。可选字段 `replace_action_id` 用于显式替代当前会话中旧的 pending 草稿；不传时如果已有未过期草稿，返回业务码 `20005`，不会静默覆盖。

  ```json
  {
    "conversation_id": "会话 UUID",
    "entry_type": "expense",
    "amount": "28.50",
    "category_id": "餐饮分类 UUID",
    "payment_method_id": "微信支付方式 UUID",
    "occurred_at": "2026-12-28T12:00:00+08:00",
    "note": "午饭牛肉面"
  }
  ```

  `occurred_at` 可省略，省略时使用当前时间；`note` 最长 500 个字符。金额经过 `money.ParseAmount` 解析为整数分，支出最终写为负数、收入写为正数。

- `GET /api/v1/actions/:id`：返回当前用户指定动作的最新状态；若 pending 已过期，会先原子标记为 `expired` 后返回。用于确认网络中断后核对动作是否已成功入账。
- `GET /api/v1/actions/pending?conversation_id=...`：返回该会话当前唯一有效的 pending 动作，数据格式为 `{"action": {...}}`；不存在或已过期时 `action` 为 `null`。
- `POST /api/v1/actions/:id/confirm`：无请求体。对 `pending` 且未过期的动作，在同一数据库事务内加行锁、条件更新为 `confirmed` 并插入唯一流水。重复确认或并发确认返回同一 `entry.id`，不会重复入账。
- `POST /api/v1/actions/:id/cancel`：无请求体。只允许取消 `pending` 动作，重复取消幂等；已确认、已过期、已替代动作返回业务错误码 `20004`。

状态机只允许 `pending → confirmed`、`pending → cancelled`、`pending → expired`；`confirmed`、`cancelled`、`expired`、`superseded` 是终态。确认时若发现过期，会先把动作原子标记为 `expired` 再返回业务错误码 `20002`。插入流水若因外键等原因失败，状态更新随事务一起回滚，动作仍为 `pending`，不会出现“已确认但没有流水”的半成品。

即使请求体不是合法 JSON、字段类型错误或 `ShouldBindJSON` 失败，HTTP 状态码仍为 200，响应体为 `{"code":10001,"message":"请求参数格式错误"}`。Handler 直接调用 `c.ShouldBindJSON`，失败时显式调用 `response.Fail`，不额外封装 Gin 的绑定方法。

### 冲正、更正、流水查询与报表

- `POST /api/v1/entries/:id/reverse`：请求体为 `{"conversation_id":"会话 UUID"}`，创建“删除”待确认动作。确认后只插入一条 `reversal`：金额为原流水相反数，分类、支付方式和 `occurred_at` 与原流水一致，并写入 `reverses_entry_id`。原流水保留。
- `POST /api/v1/entries/:id/correct`：请求体包含 `conversation_id`、`entry_type`、`amount`、`category_id`、`payment_method_id`、`occurred_at`、`note`，创建“修改”待确认动作。确认时在同一个事务中锁定原流水、检查未冲正，更新动作状态并插入两条流水：`entry_no = 1` 的全额冲正与 `entry_no = 2` 的新值。任一插入失败，动作状态和已写流水全部回滚。
- `GET /api/v1/entries`：查询当前用户的不可变流水。参数支持 `start`/`end`（RFC3339，半开区间）、`category_id`、`payment_method_id`、`entry_type`（可逗号分隔）、`limit`（默认 50，最大 200）和 `offset`。
- `GET /api/v1/reports/categories`：当前用户报表。参数 `period`（`today`、`yesterday`、`this_week`、`last_week`、`this_month`、`last_month`）及可选 `reference`（RFC3339，缺省当前时间）。

### 智能记账与模型故障降级

- `POST /api/v1/agent/messages`：请求体为 `{"conversation_id":"会话 UUID","text":"午饭牛肉面28.5，微信付的","client_message_id":"可选 UUID"}`。接口从会话 Cookie 取得当前用户，调用已有 `AgentService.ContinueConversation`，返回 `reply`、`stop_reason`、`turns`、`tool_call_count`。成功产生草稿后，手机页面通过 `GET /actions/pending` 恢复统一动作卡，不在 Agent 响应中暴露内部工具载荷。
- 模型错误在 Handler 层统一映射：超时 `50001`、限流 `50002`、网络/上游服务/鉴权配置 `50003`、非法响应 `50004`、Agent 编排失败 `50005`、请求取消 `50006`。日志记录 Kind、Provider、HTTP 状态、RequestID、RetryAfter 和耗时，不向页面返回 API Key、原始请求或上游完整错误体。
- 模型失败时，页面保留自然语言原文并显示“智能理解暂时不可用”，提供“重试智能理解”和“改用手动记账”。手动记账会尽量把原话带入备注，但金额、分类和支付方式仍需用户确认。模型失败后页面调用 `GET /actions/pending` 恢复此前已经生成的草稿；确认、取消、手动新增、查账和报表完全不依赖模型进程。
- 若账本服务本身不可达，页面提示“服务暂时不可用”，不会伪装成模型故障，也不会承诺内存中的草稿已经保存。

冲正沿用原流水的发生时间，因此会抵消原所属月份。更正后的替换流水可以使用新的金额、分类、支付方式或时间，因而允许跨分类、跨月调整。已有冲正流水的原记录不能再次冲正或更正；冲正流水本身也不能作为更正目标。

冲正和更正请求同样支持可选 `replace_action_id`。创建新动作时，后端锁定该用户会话内的当前 pending 动作并与传入 ID 比较：匹配则将旧动作原子更新为 `superseded` 后创建新动作；不匹配、已经确认/取消/过期或已被其他请求替代时返回 `20006`，不创建新动作。若旧 pending 已自然过期，创建流程会先把旧动作标记为 `expired`，再允许创建新草稿。替代与确认并发时由动作行锁串行化，只有一个结果生效。

## 本地开发

要求 Go 版本与 `go.mod` 一致，并有一个可访问的 PostgreSQL。

```bash
go mod download
go vet ./...
make test-domain
make build
```

直接运行开发配置使用 `make run`，等价于 `./bin/ledger-agent -config configs/dev/config.yaml`。切换环境使用 `make run CONFIG=configs/test/config.yaml` 或 `./bin/ledger-agent -config configs/prod/config.yaml`。`make help` 可查看构建、格式检查、静态检查、容器启停与健康检查命令。

## CI

`.github/workflows/ci.yml` 包含两个任务：

- `go-quality`：启动临时 PostgreSQL 18，检查 gofmt、运行 go vet、运行金额、时区及账本写入验收测试，并构建服务与迁移二进制。
- `compose-smoke`：在全新 GitHub runner 上执行一条命令启动，等待 Compose 健康状态，请求 `/healthz`，随后收集日志并清理。

## 分层设计

依赖方向固定为：

```text
HTTP 请求 → router → handler → service → dao → PostgreSQL
```

| 层 | 位置 | 职责 | 不应包含 |
| --- | --- | --- | --- |
| Router | `internal/router` | 中间件、URL 与 HTTP 方法、路由到 handler 的绑定 | 业务逻辑、响应结构、数据库访问 |
| Handler | `internal/handler` | 调用公共绑定方法、调用 service、把领域错误映射为业务码 | SQL、连接池、直接编排领域规则 |
| Service | `internal/service` | 应用用例编排、业务规则、超时与策略；通过自己声明的窄接口依赖持久化能力 | Gin 类型、HTTP 状态码、具体数据库驱动 |
| DAO | `internal/dao` | 基于 GORM 的连接池、查询、事务、数据库迁移和持久化实现 | HTTP 请求响应、业务用例编排 |

`cmd/server/main.go` 是组合根：创建 `dao.Postgres`，注入 `service.HealthService` 与 `service.LedgerService`，再注入对应 Handler 与 `router.New`。上层只依赖下层能力，DAO 不反向依赖 service 或 handler。迁移 SQL 位于 `internal/dao/sql`。

数据访问统一使用 GORM：`dao.Postgres` 私有持有 `*gorm.DB`，通过 `gorm.io/driver/postgres` 连接 PostgreSQL；连接池容量通过底层 `sql.DB` 设置。草稿创建使用 `Create`，状态流转使用 `Model`、`Where`、`Updates`，流水写入使用 `Create`，行锁使用 `Clauses(clause.Locking{Strength: "UPDATE"})`，查询使用 `Select`、`Where`、`Order`、`Take`、`Count`。项目代码和测试中不使用 `.Raw`；仅迁移 DDL、迁移文件中的结构变更、PostgreSQL advisory lock 和测试 schema 管理保留必要的 `.Exec`。所有 DAO 与验收测试均不直接依赖 `pgx` API，`go.mod` 中的 `pgx` 仅作为 GORM PostgreSQL 驱动的间接依赖存在。

## 目录

```text
cmd/server/              进程入口、启动与优雅退出
cmd/migrate/             手工升级与回滚迁移命令
cmd/bootstrap/           创建首个用户、默认分类/支付方式与手动记账会话
configs/dev/             开发环境：本机与 Docker Compose 配置
configs/test/            独立测试环境配置
configs/prod/            生产环境模板与本地私有配置位置
internal/config/         YAML 加载、严格校验与连接串构造
internal/router/         中间件、路由表与 handler 绑定
internal/handler/        HTTP 请求响应适配
internal/response/       统一响应结构、业务码及成功/失败公共方法
internal/security/       Argon2id 密码哈希与会话令牌
web/                     嵌入式手机手动记账页面与静态资源
internal/service/        应用用例编排、超时策略
internal/domain/         账本实体、状态枚举与业务不变量
internal/dao/            GORM PostgreSQL 访问、可逆迁移、动作与流水事务
internal/money/          人民币金额精确解析与格式化
internal/biztime/        业务时区与日、周、月区间计算
docs/product-scope.md    产品范围与非目标
compose.yaml             应用与 PostgreSQL 本地编排
Dockerfile               多阶段、非 root 运行镜像
Makefile                 常用开发命令
```
