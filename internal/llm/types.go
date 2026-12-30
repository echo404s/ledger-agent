package llm

import (
	"context"
	"encoding/json"
)

// 各模型客户端实现共同使用的消息角色常量。
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// ToolChoiceAuto 表示由模型决定是否调用工具。Request.ToolChoice 为空时
// 等同于 auto；其他取值可以是 ToolChoiceNone、ToolChoiceRequired 或精确的工具名称。
const (
	ToolChoiceAuto     = "auto"
	ToolChoiceNone     = "none"
	ToolChoiceRequired = "required"
)

// 模型客户端统一对外暴露的结束原因。
const (
	FinishReasonStop          = "stop"
	FinishReasonToolCalls     = "tool_calls"
	FinishReasonLength        = "length"
	FinishReasonContentFilter = "content_filter"
	FinishReasonUnknown       = "unknown"
)

// Client 是应用服务依赖的唯一模型调用边界。
// 每个实现只负责一次模型调用；重试和 Agent 循环由调用方负责。
type Client interface {
	Complete(ctx context.Context, request Request) (Response, error)
}

// Message 表示一条与模型供应商无关的对话消息。
//
// system 和 user 消息通常使用 Role 与 Content；assistant 消息可以只包含
// Content、只包含 ToolCalls，或两者同时存在；工具结果使用 RoleTool，
// 通过 ToolCallID 关联原工具调用，并将工具输出序列化后放入 Content。
type Message struct {
	Role       string
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
}

// ToolDefinition 描述模型可以请求调用的函数。
// Parameters 是以原始 JSON 保存的 JSON Schema，并且必须描述一个对象。
type ToolDefinition struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// ToolCall 表示模型请求的一次函数调用。Arguments 是模型生成的原始 JSON
// 对象，具体校验由工具层负责；工具结果通过 Message.ToolCallID 与 ID 关联到本次调用。
type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

// Request 包含执行一次模型补全所需的全部输入。
// 可选字段使用指针，以区分“未指定”和“显式传入零值”。
type Request struct {
	Model       string
	Messages    []Message
	Tools       []ToolDefinition
	ToolChoice  string
	Temperature *float64
	MaxTokens   *int
}

// Response 是一次成功模型调用的供应商无关结果。
// Message 始终是助手消息，工具调用保存在 Message.ToolCalls 中。
type Response struct {
	Message           Message
	FinishReason      FinishReason
	Usage             Usage
	ProviderRequestID string
}

// Usage 保存模型供应商返回的 Token 用量统计。
type Usage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// FinishReason 同时保存统一后的结束原因和供应商返回的原始值，便于排查问题。
// Reason 使用 FinishReason* 常量；供应商未提供原始值时，Raw 为空。
type FinishReason struct {
	Reason string
	Raw    string
}
