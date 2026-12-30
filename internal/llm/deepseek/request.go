package deepseek

import "encoding/json"

// chatCompletionRequest 是发送给 DeepSeek 兼容 Chat Completions 接口的非流式请求体。
// 该结构仅供 deepseek 包内部构造请求和序列化使用。
type chatCompletionRequest struct {
	Model       string        `json:"model"`
	Messages    []wireMessage `json:"messages"`
	Tools       []wireTool    `json:"tools,omitempty"`
	ToolChoice  any           `json:"tool_choice,omitempty"`
	Temperature *float64      `json:"temperature,omitempty"`
	MaxTokens   *int          `json:"max_tokens,omitempty"`
	Stream      bool          `json:"stream"`
}

// wireMessage 是上游消息结构。
// Content 使用指针，用于区分字段缺失和显式空字符串：
// Assistant 仅包含工具调用时可以省略 Content，其他角色可以显式发送空字符串。
type wireMessage struct {
	Role       string         `json:"role"`
	Content    *string        `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

// wireToolCall 是上游 Assistant 消息中的一次函数工具调用。
// Function.Arguments 必须是 JSON 字符串，而不是直接嵌入的 JSON 对象。
type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireFunctionCall `json:"function"`
}

// wireFunctionCall 描述模型请求调用的具体函数。
type wireFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// wireTool 是上游请求中的函数工具定义。
type wireTool struct {
	Type     string                 `json:"type"`
	Function wireFunctionDefinition `json:"function"`
}

// wireFunctionDefinition 描述可供模型选择的函数及其 JSON Schema 参数。
// Parameters 使用 RawMessage，序列化时直接作为 JSON 对象嵌入。
type wireFunctionDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

// wireNamedToolChoice 表示强制模型调用某个指定函数的 tool_choice 对象。
type wireNamedToolChoice struct {
	Type     string            `json:"type"`
	Function wireNamedFunction `json:"function"`
}

// wireNamedFunction 保存指定工具选择的函数名称。
type wireNamedFunction struct {
	Name string `json:"name"`
}

func stringPtr(value string) *string {
	return &value
}
