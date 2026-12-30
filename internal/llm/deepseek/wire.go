package deepseek

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/echo404/ledger-agent/internal/llm"
)

const providerName = "deepseek"

const wireToolTypeFunction = "function"

// convertMessages 将统一消息列表转换为 DeepSeek 上游消息列表。
// 当前阶段支持 system、user 文本消息，assistant 文本或历史工具调用，以及 tool 工具结果消息。
func convertMessages(messages []llm.Message) ([]wireMessage, error) {
	converted := make([]wireMessage, 0, len(messages))
	for index, message := range messages {
		wire, err := convertMessage(message)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条消息转换失败: %w", index, err)
		}
		converted = append(converted, wire)
	}
	return converted, nil
}

// convertMessage 转换一条 system、user、assistant 或 tool 消息。
// 除仅有工具调用且正文为空的 assistant 消息外，其余消息都保留 content 字段，即使内容为空字符串。
func convertMessage(message llm.Message) (wireMessage, error) {
	switch message.Role {
	case llm.RoleSystem, llm.RoleUser:
		if len(message.ToolCalls) > 0 || message.ToolCallID != "" {
			return wireMessage{}, invalidRequestError("角色 %s 的消息不能携带工具调用或工具调用 ID", message.Role)
		}
		return wireMessage{
			Role:    message.Role,
			Content: stringPtr(message.Content),
		}, nil
	case llm.RoleAssistant:
		if message.ToolCallID != "" {
			return wireMessage{}, invalidRequestError("assistant 消息不能携带工具调用 ID")
		}
		if len(message.ToolCalls) == 0 {
			return wireMessage{
				Role:    message.Role,
				Content: stringPtr(message.Content),
			}, nil
		}
		calls, err := convertToolCalls(message.ToolCalls)
		if err != nil {
			return wireMessage{}, err
		}
		var content *string
		if message.Content != "" {
			content = stringPtr(message.Content)
		}
		return wireMessage{
			Role:      message.Role,
			Content:   content,
			ToolCalls: calls,
		}, nil
	case llm.RoleTool:
		if strings.TrimSpace(message.ToolCallID) == "" {
			return wireMessage{}, invalidRequestError("tool 消息必须包含非空的 tool_call_id")
		}
		if len(message.ToolCalls) > 0 {
			return wireMessage{}, invalidRequestError("tool 消息不能携带工具调用")
		}
		return wireMessage{
			Role:       message.Role,
			Content:    stringPtr(message.Content),
			ToolCallID: message.ToolCallID,
		}, nil
	default:
		return wireMessage{}, invalidRequestError("不支持的消息角色 %q", message.Role)
	}
}

// convertToolCalls 将 Assistant 历史工具调用转换为上游格式。
// 每个工具调用的 Arguments 会从 JSON 对象压缩并编码为 JSON 字符串。
func convertToolCalls(calls []llm.ToolCall) ([]wireToolCall, error) {
	converted := make([]wireToolCall, 0, len(calls))
	seenIDs := make(map[string]struct{}, len(calls))
	for index, call := range calls {
		if strings.TrimSpace(call.ID) == "" {
			return nil, invalidRequestError("第 %d 个工具调用缺少 id", index+1)
		}
		if _, exists := seenIDs[call.ID]; exists {
			return nil, invalidRequestError("工具调用 id %q 重复", call.ID)
		}
		seenIDs[call.ID] = struct{}{}
		if strings.TrimSpace(call.Name) == "" {
			return nil, invalidRequestError("第 %d 个工具调用缺少函数名称", index+1)
		}
		arguments, err := encodeToolArguments(call.Arguments)
		if err != nil {
			return nil, err
		}
		converted = append(converted, wireToolCall{
			ID:   call.ID,
			Type: wireToolTypeFunction,
			Function: wireFunctionCall{
				Name:      call.Name,
				Arguments: arguments,
			},
		})
	}
	return converted, nil
}

// convertTools 将统一工具定义转换为 DeepSeek 上游工具列表。
// 未提供工具时返回 nil，使序列化后的请求省略 tools 字段。
func convertTools(definitions []llm.ToolDefinition) ([]wireTool, error) {
	if len(definitions) == 0 {
		return nil, nil
	}
	converted := make([]wireTool, 0, len(definitions))
	seenNames := make(map[string]struct{}, len(definitions))
	for index, definition := range definitions {
		if strings.TrimSpace(definition.Name) == "" {
			return nil, invalidRequestError("第 %d 个工具定义缺少名称", index+1)
		}
		if _, exists := seenNames[definition.Name]; exists {
			return nil, invalidRequestError("工具名称 %q 重复", definition.Name)
		}
		seenNames[definition.Name] = struct{}{}
		parameters, err := encodeToolParameters(definition.Parameters)
		if err != nil {
			return nil, fmt.Errorf("工具 %q 的参数定义无效: %w", definition.Name, err)
		}
		converted = append(converted, wireTool{
			Type: wireToolTypeFunction,
			Function: wireFunctionDefinition{
				Name:        definition.Name,
				Description: definition.Description,
				Parameters:  parameters,
			},
		})
	}
	return converted, nil
}

// convertToolChoice 将统一工具选择策略转换为上游 tool_choice。
// 上游值可以是字符串，也可以是强制调用指定函数的对象。
func convertToolChoice(choice string, definitions []llm.ToolDefinition) (any, error) {
	choice = strings.TrimSpace(choice)
	if len(definitions) == 0 {
		switch choice {
		case "", llm.ToolChoiceAuto, llm.ToolChoiceNone:
			return nil, nil
		default:
			return nil, invalidRequestError("未提供工具时 tool_choice 只能是空、auto 或 none")
		}
	}
	switch choice {
	case "", llm.ToolChoiceAuto:
		return llm.ToolChoiceAuto, nil
	case llm.ToolChoiceNone:
		return llm.ToolChoiceNone, nil
	case llm.ToolChoiceRequired:
		return llm.ToolChoiceRequired, nil
	default:
		for _, definition := range definitions {
			if definition.Name == choice {
				return wireNamedToolChoice{
					Type:     wireToolTypeFunction,
					Function: wireNamedFunction{Name: choice},
				}, nil
			}
		}
		return nil, invalidRequestError("tool_choice 指定的工具 %q 不在 tools 中", choice)
	}
}

// encodeToolParameters 校验并压缩工具的 JSON Schema 参数定义。
// 返回值保留原始 JSON 结构，序列化时仍作为对象嵌入 function.parameters。
func encodeToolParameters(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, invalidRequestError("工具参数定义不能为空")
	}
	if !json.Valid(trimmed) {
		return nil, invalidRequestError("工具参数定义不是合法 JSON")
	}
	if trimmed[0] != '{' {
		return nil, invalidRequestError("工具参数定义必须是 JSON 对象")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return nil, invalidRequestError("压缩工具参数定义失败: %v", err)
	}
	return append(json.RawMessage(nil), compact.Bytes()...), nil
}

// encodeToolArguments 校验并压缩工具参数，使其可作为上游 arguments 字符串发送。
func encodeToolArguments(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", invalidRequestError("工具调用 arguments 不能为空")
	}
	if !json.Valid(trimmed) {
		return "", invalidRequestError("工具调用 arguments 不是合法 JSON")
	}
	if trimmed[0] != '{' {
		return "", invalidRequestError("工具调用 arguments 必须是 JSON 对象")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return "", invalidRequestError("压缩工具调用 arguments 失败: %v", err)
	}
	return compact.String(), nil
}

// invalidRequestError 创建请求构造阶段的统一错误。
func invalidRequestError(format string, args ...any) error {
	return llm.NewError(llm.KindInvalidRequest, providerName, fmt.Sprintf(format, args...), nil)
}
