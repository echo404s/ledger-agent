# ledger-agent

一个用 Go 编写的单人自托管个人记账 Agent。目标是在手机上输入一句“午饭牛肉面 28，微信付的”，确认后安全入账，并能用自然语言查询消费。

详细产品边界见 [docs/product-scope.md](docs/product-scope.md)。

> 当前进度：项目第一步已经完成，工程基础已经就绪。这是整个项目的第一步，仓库现已包含 YAML 配置、HTTP 健康检查、PostgreSQL 连接、嵌入式迁移、Docker Compose、Makefile 与 CI；记账业务接口将在后续步骤实现。

## 一条命令启动

前置条件：已安装带 Compose v2 的 Docker，并确保本机 `8080` 和 `5432` 端口空闲。无需创建环境变量文件，应用使用镜像内的 `configs/dev/compose.yaml`。

```bash
docker compose up --build --detach --wait
```

该命令会构建 Go 镜像，启动 PostgreSQL，等待数据库健康，启动应用并自动执行迁移，最后等待应用健康检查通过。首次构建需要下载 Go 模块、Docker 基础镜像和 PostgreSQL 镜像。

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

`dev` 配置只保存本地开发凭据，Compose 数据库服务使用同一组本地值。`test` 使用独立端口和数据库名，防止与开发数据混用。`prod/config.yaml` 中的 `database.internal`、`ledger_app`、`REPLACE_WITH_PRODUCTION_SECRET` 都是部署前必须替换的占位符；真实生产配置应放在仓库外或 `.gitignore` 覆盖的 `configs/prod/*.local.yaml`、`configs/prod/*.secret.yaml`。部署时还应限制数据库网络暴露，并按实际 TLS 终止方式设置 `database.ssl_mode`。

## 启动时发生什么

1. 读取并严格解析 `-config` 指向的 YAML，校验字段、类型和边界；不合法直接退出。
2. 建立 PostgreSQL 连接池，在 `database.connect_timeout` 内重试连接。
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
go vet ./...
go build -o bin/ledger-agent ./cmd/server
```

直接运行开发配置使用 `make run`，等价于 `./bin/ledger-agent -config configs/dev/config.yaml`。切换环境使用 `make run CONFIG=configs/test/config.yaml` 或 `./bin/ledger-agent -config configs/prod/config.yaml`。`make help` 可查看构建、格式检查、静态检查、容器启停与健康检查命令。

## CI

`.github/workflows/ci.yml` 包含两个任务：

- `go-quality`：检查 gofmt、运行 go vet 并构建二进制。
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

`cmd/server/main.go` 是组合根：创建 `dao.Postgres`，注入 `service.HealthService`，再注入 `handler.HealthHandler` 与 `router.New`。上层只依赖下层能力，DAO 不反向依赖 service 或 handler。迁移 SQL 位于 `internal/dao/sql`。

## 目录

```text
cmd/server/              进程入口、启动与优雅退出
configs/dev/             开发环境：本机与 Docker Compose 配置
configs/test/            独立测试环境配置
configs/prod/            生产环境模板与本地私有配置位置
internal/config/         YAML 加载、严格校验与连接串构造
internal/router/         中间件、路由表与 handler 绑定
internal/handler/        HTTP 请求响应适配
internal/service/        应用用例编排、超时策略
internal/dao/            PostgreSQL 连接池、迁移、后续查询与事务
docs/product-scope.md    产品范围与非目标
compose.yaml             应用与 PostgreSQL 本地编排
Dockerfile               多阶段、非 root 运行镜像
Makefile                 常用开发命令
```
