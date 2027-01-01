# API 业务码与统一响应约定

所有 `/api/v1` 业务接口统一返回 HTTP 200，调用结果由响应体中的 `code` 判断。`code = 0` 表示成功，其他值表示业务失败。`/livez` 与 `/healthz` 是基础设施探针，保持各自的 HTTP 健康检查语义，不使用业务响应包装。

## 响应结构

成功：

```json
{
  "code": 0,
  "message": "success",
  "data": {}
}
```

失败：

```json
{
  "code": 10001,
  "message": "请求参数格式错误"
}
```

`data` 在失败响应中省略。消息用于展示与排查，客户端逻辑应判断稳定的数字 `code`，不要解析 `message`。

## 业务码

| code | 名称 | 含义 |
| --- | --- | --- |
| 0 | `CodeSuccess` | 成功 |
| 10001 | `CodeInvalidRequest` | 请求体无法绑定为合法 JSON，或 JSON 字段类型不匹配 |
| 10002 | `CodeInvalidInput` | 请求格式正确，但字段值或业务校验失败 |
| 10003 | `CodeReferenceNotFound` | 引用的用户、会话、分类或支付方式不存在 |
| 10004 | `CodeRouteNotFound` | 请求的接口不存在 |
| 10005 | `CodeMethodNotAllowed` | 接口存在，但 HTTP 方法不允许 |
| 40001 | `CodeUnauthorized` | 未登录，或会话过期、被撤销 |
| 40002 | `CodeInvalidCredentials` | 用户名或密码错误 |
| 40003 | `CodeUsernameTaken` | 创建用户时用户名已存在 |
| 20001 | `CodeActionNotFound` | 待确认动作不存在或不属于当前用户 |
| 20002 | `CodeActionExpired` | 待确认动作已经过期 |
| 20003 | `CodeActionNotConfirmable` | 当前动作状态不允许确认 |
| 20004 | `CodeActionNotCancellable` | 当前动作状态不允许取消 |
| 20005 | `CodeActionAlreadyPending` | 当前会话已存在待确认动作 |
| 20006 | `CodeActionVersionConflict` | 待替代动作已不是当前 pending，或已被确认、取消、过期、替代 |
| 30001 | `CodeLedgerInconsistent` | 已确认动作缺少对应流水，数据不一致 |
| 30002 | `CodeEntryNotFound` | 要冲正或更正的流水不存在，或不属于当前用户 |
| 30003 | `CodeEntryAlreadyReversed` | 该流水已经被冲正，不能再次冲正或更正 |
| 30004 | `CodeEntryNotCorrectable` | 冲正流水不能再作为冲正或更正目标 |
| 50001 | `CodeModelTimeout` | 模型调用超时，本次没有入账 |
| 50002 | `CodeModelRateLimited` | 模型服务限流，可稍后重试 |
| 50003 | `CodeModelUnavailable` | 模型网络、服务端、鉴权或配置问题，对外统一提示智能服务不可用 |
| 50004 | `CodeModelInvalidResponse` | 模型响应结构、工具调用参数或协议解析失败 |
| 50005 | `CodeAgentFailed` | Agent 轮次、工具限制或未分类编排失败 |
| 50006 | `CodeRequestCanceled` | 请求被用户或服务关闭主动取消 |
| 99999 | `CodeInternalError` | 未分类的内部错误或 panic |

## 公共方法

公共实现位于 `internal/response`，Handler 不直接调用 `c.JSON` 拼装业务响应：

```go
response.OK(c, data)                         // HTTP 200，code = 0
response.Fail(c, response.CodeInvalidInput, "") // HTTP 200，使用错误码默认消息
```

请求体绑定由 Handler 直接调用 Gin 的 `c.ShouldBindJSON(&request)` 完成，不封装绑定方法。绑定失败时，Handler 显式调用 `response.Fail(c, response.CodeInvalidRequest, "")` 并返回，保持 HTTP 200 和业务码 `10001`。

领域错误在 Handler 层通过 `errors.Is` 映射为业务码，Service 与 DAO 不依赖 HTTP 或响应包。未知路由、方法不允许和 panic 恢复也使用同一响应结构。
