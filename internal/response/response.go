// Package response defines the common API envelope, business codes, and
// handler helpers. Business responses use HTTP 200 and carry their outcome in
// the JSON code field; infrastructure health probes are intentionally separate.
package response

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// BusinessCode is a stable numeric code returned to API clients.
type BusinessCode int

const (
	CodeSuccess               BusinessCode = 0
	CodeInvalidRequest        BusinessCode = 10001
	CodeInvalidInput          BusinessCode = 10002
	CodeReferenceNotFound     BusinessCode = 10003
	CodeRouteNotFound         BusinessCode = 10004
	CodeMethodNotAllowed      BusinessCode = 10005
	CodeUnauthorized          BusinessCode = 40001
	CodeInvalidCredentials    BusinessCode = 40002
	CodeUsernameTaken         BusinessCode = 40003
	CodeActionNotFound        BusinessCode = 20001
	CodeActionExpired         BusinessCode = 20002
	CodeActionNotConfirmable  BusinessCode = 20003
	CodeActionNotCancellable  BusinessCode = 20004
	CodeActionAlreadyPending  BusinessCode = 20005
	CodeActionVersionConflict BusinessCode = 20006
	CodeLedgerInconsistent    BusinessCode = 30001
	CodeEntryNotFound         BusinessCode = 30002
	CodeEntryAlreadyReversed  BusinessCode = 30003
	CodeEntryNotCorrectable   BusinessCode = 30004
	CodeModelTimeout          BusinessCode = 50001
	CodeModelRateLimited      BusinessCode = 50002
	CodeModelUnavailable      BusinessCode = 50003
	CodeModelInvalidResponse  BusinessCode = 50004
	CodeAgentFailed           BusinessCode = 50005
	CodeRequestCanceled       BusinessCode = 50006
	CodeInternalError         BusinessCode = 99999
)

// Envelope is the single response shape for business APIs.
type Envelope struct {
	Code    BusinessCode `json:"code"`
	Message string       `json:"message"`
	Data    any          `json:"data,omitempty"`
}

// Message returns the default human-readable message for a business code.
func (c BusinessCode) Message() string {
	switch c {
	case CodeSuccess:
		return "success"
	case CodeInvalidRequest:
		return "请求参数格式错误"
	case CodeInvalidInput:
		return "请求参数校验失败"
	case CodeReferenceNotFound:
		return "引用的数据不存在"
	case CodeRouteNotFound:
		return "接口不存在"
	case CodeMethodNotAllowed:
		return "请求方法不被允许"
	case CodeUnauthorized:
		return "未登录或会话已失效"
	case CodeInvalidCredentials:
		return "用户名或密码错误"
	case CodeUsernameTaken:
		return "用户名已存在"
	case CodeActionNotFound:
		return "待确认动作不存在"
	case CodeActionExpired:
		return "待确认动作已过期"
	case CodeActionNotConfirmable:
		return "当前状态不允许确认"
	case CodeActionNotCancellable:
		return "当前状态不允许取消"
	case CodeActionAlreadyPending:
		return "当前会话已有待确认动作"
	case CodeActionVersionConflict:
		return "待确认动作状态已变化，请刷新后重试"
	case CodeLedgerInconsistent:
		return "已确认动作缺少对应流水"
	case CodeEntryNotFound:
		return "流水不存在"
	case CodeEntryAlreadyReversed:
		return "流水已被冲正"
	case CodeEntryNotCorrectable:
		return "该流水不支持冲正或更正"
	case CodeModelTimeout:
		return "模型响应超时，本次没有入账，请重试或改用手动记账"
	case CodeModelRateLimited:
		return "模型服务当前繁忙，请稍后重试或改用手动记账"
	case CodeModelUnavailable:
		return "智能服务暂时不可用，请重试或改用手动记账"
	case CodeModelInvalidResponse:
		return "模型返回内容无法安全解析，请重试或改用手动记账"
	case CodeAgentFailed:
		return "智能理解未完成，请重试或改用手动记账"
	case CodeRequestCanceled:
		return "请求已取消"
	default:
		return "服务器内部错误"
	}
}

// OK writes a successful business response with HTTP 200.
func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, Envelope{
		Code:    CodeSuccess,
		Message: CodeSuccess.Message(),
		Data:    data,
	})
}

// Fail writes a failed business response with HTTP 200. An empty message uses
// the code's default message.
func Fail(c *gin.Context, code BusinessCode, message string) {
	if message == "" {
		message = code.Message()
	}
	c.JSON(http.StatusOK, Envelope{
		Code:    code,
		Message: message,
	})
}
