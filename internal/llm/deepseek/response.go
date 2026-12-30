package deepseek

import "encoding/json"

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
