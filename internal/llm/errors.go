package llm

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Kind 表示模型调用错误的统一分类。
type Kind string

const (
	// KindTimeout 表示单次模型调用超时，通常可以重试。
	KindTimeout Kind = "timeout"
	// KindCanceled 表示调用方主动取消，不应重试。
	KindCanceled Kind = "canceled"
	// KindNetwork 表示 DNS、连接、TLS 或连接中断等网络错误，通常可以重试。
	KindNetwork Kind = "network"
	// KindRateLimited 表示供应商限流，通常可以重试。
	KindRateLimited Kind = "rate_limited"
	// KindServer 表示供应商服务端错误，通常可以重试。
	KindServer Kind = "server"
	// KindAuthentication 表示鉴权或权限失败，不应重试。
	KindAuthentication Kind = "authentication"
	// KindInvalidRequest 表示请求参数、模型名或接口配置不合法，不应重试。
	KindInvalidRequest Kind = "invalid_request"
	// KindProtocol 表示供应商返回了成功状态码，但响应结构或工具参数不合法。
	KindProtocol Kind = "protocol"
	// KindUnknown 表示无法归入其他种类的错误。
	KindUnknown Kind = "unknown"
)

// Error 是模型客户端返回的结构化错误。它保留供应商、HTTP 状态码、请求 ID
// 和重试提示等信息，但不保存 API Key 或完整敏感请求体。
type Error struct {
	Kind         Kind
	Provider     string
	HTTPStatus   int
	ProviderCode string
	RequestID    string
	RetryAfter   time.Duration
	Message      string
	Err          error
}

// NewError 创建不包含 HTTP 状态信息的结构化模型错误。
func NewError(kind Kind, provider, message string, cause error) *Error {
	if kind == "" {
		kind = KindUnknown
	}
	return &Error{
		Kind:     kind,
		Provider: provider,
		Message:  message,
		Err:      cause,
	}
}

// NewHTTPError 根据 HTTP 状态码创建结构化模型错误，并自动完成错误分类。
func NewHTTPError(provider string, statusCode int, providerCode, requestID, message string, cause error) *Error {
	return &Error{
		Kind:         ClassifyHTTPStatus(statusCode),
		Provider:     provider,
		HTTPStatus:   statusCode,
		ProviderCode: providerCode,
		RequestID:    requestID,
		Message:      message,
		Err:          cause,
	}
}

// Error 实现 error 接口，输出足以排查问题的结构化信息。
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	var builder strings.Builder
	builder.WriteString("llm 调用失败")
	kind := e.Kind
	if kind == "" {
		kind = KindUnknown
	}
	fmt.Fprintf(&builder, ": kind=%s", kind)
	if e.Provider != "" {
		fmt.Fprintf(&builder, " provider=%s", e.Provider)
	}
	if e.HTTPStatus != 0 {
		fmt.Fprintf(&builder, " status=%d", e.HTTPStatus)
	}
	if e.ProviderCode != "" {
		fmt.Fprintf(&builder, " provider_code=%s", e.ProviderCode)
	}
	if e.RequestID != "" {
		fmt.Fprintf(&builder, " request_id=%s", e.RequestID)
	}
	if e.RetryAfter > 0 {
		fmt.Fprintf(&builder, " retry_after=%s", e.RetryAfter)
	}
	if e.Message != "" {
		fmt.Fprintf(&builder, ": %s", e.Message)
	}
	if e.Err != nil {
		fmt.Fprintf(&builder, ": %v", e.Err)
	}
	return builder.String()
}

// Unwrap 返回底层错误，使 errors.Is 和 errors.As 可以检查原始原因。
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Retryable 返回当前错误是否适合由上层按策略重试。
// 取消、鉴权失败、请求错误、协议错误和未知错误默认不重试。
func (e *Error) Retryable() bool {
	if e == nil {
		return false
	}
	switch e.Kind {
	case KindTimeout, KindNetwork, KindRateLimited, KindServer:
		return true
	default:
		return false
	}
}

// ClassifyHTTPStatus 将模型供应商的 HTTP 状态码映射为统一错误种类。
func ClassifyHTTPStatus(statusCode int) Kind {
	switch {
	case statusCode == http.StatusRequestTimeout:
		return KindTimeout
	case statusCode == http.StatusTooManyRequests:
		return KindRateLimited
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return KindAuthentication
	case statusCode >= 400 && statusCode < 500:
		return KindInvalidRequest
	case statusCode >= 500 && statusCode < 600:
		return KindServer
	default:
		return KindUnknown
	}
}

// ParseRetryAfter 解析 Retry-After 响应头，支持秒数和 HTTP 日期两种格式。
// 无法解析、值为负数或日期已经过去时返回零；now 用于确定日期格式的等待时长。
func ParseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 || seconds > math.MaxInt64/int64(time.Second) {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	retryAt, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	wait := retryAt.Sub(now)
	if wait <= 0 {
		return 0
	}
	return wait
}
