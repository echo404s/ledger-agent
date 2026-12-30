package deepseek

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/echo404/ledger-agent/internal/llm"
)

// chatCompletionResponse 是 DeepSeek 兼容 Chat Completions 接口的成功响应体。
type chatCompletionResponse struct {
	ID      string               `json:"id"`
	Object  string               `json:"object,omitempty"`
	Created int64                `json:"created,omitempty"`
	Model   string               `json:"model,omitempty"`
	Choices []wireResponseChoice `json:"choices"`
	Usage   wireUsage            `json:"usage"`
}

// wireResponseChoice 表示成功响应中的一个候选结果。
type wireResponseChoice struct {
	Index        int                 `json:"index"`
	Message      wireResponseMessage `json:"message"`
	FinishReason string              `json:"finish_reason"`
}

// wireResponseMessage 表示模型返回的 Assistant 消息。
// Content 使用指针，以兼容纯工具调用响应中 content 为 null 或字段缺失的情况。
type wireResponseMessage struct {
	Role             string                 `json:"role"`
	Content          *string                `json:"content"`
	ReasoningContent *string                `json:"reasoning_content,omitempty"`
	ToolCalls        []wireResponseToolCall `json:"tool_calls,omitempty"`
}

// wireResponseToolCall 表示上游响应中的一次函数工具调用。
// Arguments 保持上游原始 JSON 字符串，后续解析阶段再转换为内部 json.RawMessage。
type wireResponseToolCall struct {
	Index    int                      `json:"index,omitempty"`
	ID       string                   `json:"id"`
	Type     string                   `json:"type"`
	Function wireResponseFunctionCall `json:"function"`
}

// wireResponseFunctionCall 保存模型请求调用的函数名称和 JSON 字符串参数。
type wireResponseFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// wireUsage 保存上游响应中的 Token 用量。
type wireUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// errorResponse 是 DeepSeek 兼容接口返回的上游错误响应体。
type errorResponse struct {
	Error   *wireAPIError `json:"error,omitempty"`
	Message string        `json:"message,omitempty"`
}

// wireAPIError 描述上游错误对象。
// Code 和 Param 使用 RawMessage，兼容字符串、数字或 null 等不同返回形式。
type wireAPIError struct {
	Message string          `json:"message"`
	Type    string          `json:"type"`
	Param   json.RawMessage `json:"param,omitempty"`
	Code    json.RawMessage `json:"code,omitempty"`
}

const maxProviderErrorMessageRunes = 1024

// parseUpstreamError 从上游错误响应体中提取供应商标识码和错误消息。
// 优先使用 error.code；缺失或为 null 时回退到 error.type。消息为空时回退到顶层 message。
// 响应体不是合法 JSON 或结构不符合预期时返回两个空字符串，由调用方继续按 HTTP 状态码分类。
func parseUpstreamError(body []byte) (providerCode, message string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return "", ""
	}
	var parsed errorResponse
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return "", ""
	}
	if parsed.Error != nil {
		message = strings.TrimSpace(parsed.Error.Message)
		providerCode = decodeRawScalar(parsed.Error.Code)
		if providerCode == "" {
			providerCode = strings.TrimSpace(parsed.Error.Type)
		}
	}
	if message == "" {
		message = strings.TrimSpace(parsed.Message)
	}
	return providerCode, truncateErrorMessage(message)
}

// decodeRawScalar 将错误码原始值转换为字符串，支持 JSON 字符串、数字和 null。
func decodeRawScalar(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return strings.TrimSpace(text)
	}
	var number json.Number
	if err := json.Unmarshal(trimmed, &number); err == nil {
		return number.String()
	}
	return ""
}

// truncateErrorMessage 按 Unicode 字符数限制上游消息长度，避免异常长错误占满日志。
func truncateErrorMessage(message string) string {
	runes := []rune(message)
	if len(runes) <= maxProviderErrorMessageRunes {
		return message
	}
	return string(runes[:maxProviderErrorMessageRunes]) + "…"
}

// mapHTTPError 将非成功 HTTP 响应映射为结构化模型错误。
// 状态码决定错误种类；响应体提供供应商标识码和消息；响应头提供请求 ID 与重试等待时间。
func mapHTTPError(statusCode int, header http.Header, body []byte, now time.Time) *llm.Error {
	providerCode, message := parseUpstreamError(body)
	requestID := extractRequestID(header)
	modelErr := llm.NewHTTPError(
		providerName,
		statusCode,
		providerCode,
		requestID,
		message,
		nil,
	)
	if retryAfter := llm.ParseRetryAfter(header.Get("Retry-After"), now); retryAfter > 0 {
		modelErr.RetryAfter = retryAfter
	}
	return modelErr
}

// extractRequestID 从响应头中提取上游请求或追踪 ID，优先使用 DeepSeek trace ID。
func extractRequestID(header http.Header) string {
	if header == nil {
		return ""
	}
	for _, name := range []string{"x-ds-trace-id", "x-request-id"} {
		if value := strings.TrimSpace(header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

// mapFinishReason 将上游结束原因映射为内部统一常量，并保留上游原始值。
// 空值或无法识别的值统一映射为 FinishReasonUnknown。
func mapFinishReason(raw string) llm.FinishReason {
	var reason string
	switch strings.TrimSpace(raw) {
	case llm.FinishReasonStop:
		reason = llm.FinishReasonStop
	case llm.FinishReasonToolCalls:
		reason = llm.FinishReasonToolCalls
	case llm.FinishReasonLength:
		reason = llm.FinishReasonLength
	case llm.FinishReasonContentFilter:
		reason = llm.FinishReasonContentFilter
	default:
		reason = llm.FinishReasonUnknown
	}
	return llm.FinishReason{Reason: reason, Raw: raw}
}

// mapUsage 将上游 Token 用量转换为内部统一结构。
// 上游未返回用量时，wireUsage 的零值会映射为内部零值。
func mapUsage(usage wireUsage) llm.Usage {
	return llm.Usage{
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		TotalTokens:      usage.TotalTokens,
	}
}

// convertChatCompletionResponse 将上游成功响应转换为内部统一响应。
// 当前只取第一个候选结果；choices 为空、角色错误或 Tool Calls 不一致时返回协议错误。
func convertChatCompletionResponse(response chatCompletionResponse) (llm.Response, error) {
	if len(response.Choices) == 0 {
		return llm.Response{}, protocolError("响应 choices 不能为空")
	}
	choice := response.Choices[0]
	role := strings.TrimSpace(choice.Message.Role)
	if role != "" && role != llm.RoleAssistant {
		return llm.Response{}, protocolError("响应消息角色必须为 assistant，实际为 %q", choice.Message.Role)
	}

	toolCalls, err := convertResponseToolCalls(choice.Message.ToolCalls)
	if err != nil {
		return llm.Response{}, err
	}
	finishReason := mapFinishReason(choice.FinishReason)
	if finishReason.Reason == llm.FinishReasonToolCalls && len(toolCalls) == 0 {
		return llm.Response{}, protocolError("结束原因为 tool_calls，但响应未包含工具调用")
	}

	content := ""
	if choice.Message.Content != nil {
		content = *choice.Message.Content
	}
	return llm.Response{
		Message: llm.Message{
			Role:      llm.RoleAssistant,
			Content:   content,
			ToolCalls: toolCalls,
		},
		FinishReason:      finishReason,
		Usage:             mapUsage(response.Usage),
		ProviderRequestID: response.ID,
	}, nil
}

// convertResponseToolCalls 将上游工具调用列表转换为内部工具调用列表。
// ID 和函数名称必须非空且 ID 不可重复，类型必须为 function。
func convertResponseToolCalls(calls []wireResponseToolCall) ([]llm.ToolCall, error) {
	if len(calls) == 0 {
		return nil, nil
	}
	converted := make([]llm.ToolCall, 0, len(calls))
	seenIDs := make(map[string]struct{}, len(calls))
	for index, call := range calls {
		id := strings.TrimSpace(call.ID)
		if id == "" {
			return nil, protocolError("第 %d 个工具调用缺少 id", index+1)
		}
		if _, exists := seenIDs[id]; exists {
			return nil, protocolError("工具调用 id %q 重复", id)
		}
		seenIDs[id] = struct{}{}
		if call.Type != wireToolTypeFunction {
			return nil, protocolError("第 %d 个工具调用类型必须为 function，实际为 %q", index+1, call.Type)
		}
		name := strings.TrimSpace(call.Function.Name)
		if name == "" {
			return nil, protocolError("第 %d 个工具调用缺少函数名称", index+1)
		}
		arguments, err := parseToolCallArguments(call.Function.Arguments)
		if err != nil {
			return nil, fmt.Errorf("第 %d 个工具调用参数无效: %w", index+1, err)
		}
		converted = append(converted, llm.ToolCall{
			ID:        id,
			Name:      name,
			Arguments: arguments,
		})
	}
	return converted, nil
}

// parseToolCallArguments 解析并校验上游工具调用参数。
// 上游 arguments 是 JSON 字符串，解析后必须是非空合法 JSON 对象，并压缩为内部 RawMessage。
func parseToolCallArguments(raw string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 {
		return nil, protocolError("arguments 不能为空")
	}
	if !json.Valid(trimmed) {
		return nil, protocolError("arguments 不是合法 JSON")
	}
	if trimmed[0] != '{' {
		return nil, protocolError("arguments 必须是 JSON 对象")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return nil, protocolError("压缩 arguments 失败: %v", err)
	}
	return append(json.RawMessage(nil), compact.Bytes()...), nil
}

// protocolError 创建响应解析阶段的统一协议错误。
func protocolError(format string, args ...any) error {
	return llm.NewError(llm.KindProtocol, providerName, fmt.Sprintf(format, args...), nil)
}
