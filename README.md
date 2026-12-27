# ledger-agent

一个用 Go 编写的单人自托管个人记账 Agent。目标是在手机上输入一句“午饭牛肉面 28，微信付的”，确认后安全入账，并能用自然语言查询消费。

详细产品边界见 [docs/product-scope.md](docs/product-scope.md)。

> 当前进度：Day 1 工程基础。仓库已包含配置、HTTP 健康检查、PostgreSQL 连接、嵌入式迁移、Docker Compose、Makefile 与 CI；还没有开始记账业务接口。

## 一条命令启动

前置条件：已安装带 Compose v2 的 Docker，并确保本机 `8080` 和 `5432` 端口空闲。无需先创建 `.env`，Compose 内置仅用于本地开发的默认值。

```bash
docker compose up --build --detach --wait
```

该命令会构建 Go 镜像，启动 PostgreSQL，等待数据库健康，启动应用并自动执行迁移，最后等待应用健康检查通过。首次构建需要下载 Go 模块、Docker 基础镜像和 PostgreSQL 镜像。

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

应用只从环境变量读取配置，不提交密钥。`.env.example` 可作为本地开发模板；Compose 会自动读取同目录 `.env`，没有时使用安全的本地开发默认值。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `APP_ENV` | `development` | `development`、`test` 或 `production`；生产使用 JSON 日志和 Gin release 模式 |
| `LOG_LEVEL` | `info` | `debug`、`info`、`warn`、`error` |
| `APP_TIMEZONE` | `Asia/Shanghai` | 业务日期、周、月边界使用的 IANA 时区 |
| `HTTP_ADDR` | `:8080` | HTTP 监听地址；容器内固定为 `:8080` |
| `DB_HOST` | `127.0.0.1` | PostgreSQL 主机；Compose 内覆盖为 `postgres` |
| `DB_PORT` | `5432` | PostgreSQL 端口 |
| `DB_USER` | `ledger` | 数据库用户 |
| `DB_PASSWORD` | 无默认值 | 应用要求非空；Compose 本地默认 `ledger_local_password` |
| `DB_NAME` | `ledger` | 数据库名 |
| `DB_SSLMODE` | `disable` | PostgreSQL SSL 模式；容器内本地网络使用 `disable` |
| `DB_MAX_CONNS` | `8` | 连接池最大连接数，范围 1–100 |
| `DB_CONNECT_TIMEOUT` | `30s` | 启动时等待数据库可用的上限 |
| `DB_HEALTH_TIMEOUT` | `2s` | 每次健康检查的数据库查询上限 |
| `SHUTDOWN_TIMEOUT` | `10s` | SIGINT/SIGTERM 后优雅退出上限 |

部署到公网前必须替换默认数据库密码、限制数据库网络暴露，并在 TLS 终止层或数据库支持时启用相应 SSL 配置。

## 启动时发生什么

1. 校验环境变量；配置不合法直接退出。
2. 建立 PostgreSQL 连接池，在 `DB_CONNECT_TIMEOUT` 内重试连接。
3. 取得 PostgreSQL advisory lock，按版本执行尚未应用的嵌入式 SQL 迁移，每个迁移各自在事务中提交。
4. 记录迁移版本并开始监听 HTTP；收到退出信号后停止接收新请求并优雅关闭连接池。

已应用迁移的校验和记录在 `schema_migrations`。修改一个已经应用的旧迁移会导致启动失败并提示校验和不一致；结构变化应新增迁移文件。

### 当前迁移

`000001_create_core_schema.sql` 建立后续账本开发所需的基础表和约束：用户、支付方式、分类、会话、消息、待确认动作和不可变流水。金额为带方向整数分；支出为负、收入为正；冲正通过原记录关联且每条原记录最多被冲正一次。

## 端点

- `GET /livez`：进程存活检查，不访问数据库。
- `GET /healthz`：就绪健康检查，执行带超时的数据库 `Ping`。数据库不可用时返回 HTTP 503，不向客户端暴露内部错误。

## 本地开发

要求 Go 版本与 `go.mod` 一致，并有一个可访问的 PostgreSQL。

```bash
go mod download
go test ./...
go vet ./...
go build -o bin/ledger-agent ./cmd/server
```

数据库迁移测试默认跳过；设置 `TEST_DATABASE_URL` 后运行真实 PostgreSQL 集成测试：

```bash
TEST_DATABASE_URL='postgres://ledger:ledger_local_password@127.0.0.1:5432/ledger?sslmode=disable' go test ./internal/dao -run TestPostgresMigrate -v
```

直接用本机 Go 运行服务：先复制 `.env.example` 为 `.env` 并按需调整，再执行 `make run`。`make help` 可查看构建、测试、容器启停与健康检查命令。

## CI

`.github/workflows/ci.yml` 包含两个任务：

- `go-quality`：连接临时 PostgreSQL 服务，检查 gofmt、运行 go vet、竞态测试和构建。
- `compose-smoke`：在全新 GitHub runner 上执行一条命令启动，等待 Compose 健康状态，请求 `/healthz`，随后收集日志并清理。

## 分层设计

依赖方向固定为：

```text
HTTP 请求 → router → handler → service → dao → PostgreSQL
```

| 层 | 位置 | 职责 | 不应包含 |
| --- | --- | --- | --- |
| Router | `internal/router` | 中间件、URL 与 HTTP 方法、路由到 handler 的绑定 | 业务逻辑、响应结构、数据库访问 |
| Handler | `internal/handler` | 解析请求、调用 service、映射 HTTP 状态码与响应 JSON | SQL、连接池、直接编排领域规则 |
| Service | `internal/service` | 应用用例编排、业务规则、超时与策略；通过自己声明的窄接口依赖持久化能力 | Gin 类型、HTTP 状态码、具体数据库驱动 |
| DAO | `internal/dao` | 连接池、查询、事务、数据库迁移和持久化实现 | HTTP 请求响应、业务用例编排 |

`cmd/server/main.go` 是组合根：创建 `dao.Postgres`，注入 `service.HealthService`，再注入 `handler.HealthHandler` 与 `router.New`。上层只依赖下层能力，DAO 不反向依赖 service 或 handler。各层测试与实现放在同一包内；迁移 SQL 位于 `internal/dao/sql`。

## 目录

```text
cmd/server/              进程入口、启动与优雅退出
internal/config/         环境变量加载、校验与连接串构造
internal/router/         中间件、路由表与 handler 绑定
internal/handler/        HTTP 请求响应适配
internal/service/        应用用例编排、超时策略
internal/dao/            PostgreSQL 连接池、迁移、后续查询与事务
docs/product-scope.md    产品范围与非目标
compose.yaml             应用与 PostgreSQL 本地编排
Dockerfile               多阶段、非 root 运行镜像
Makefile                 常用开发命令
```
