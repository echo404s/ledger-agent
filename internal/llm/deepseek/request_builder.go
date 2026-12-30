package deepseek

import (
	"fmt"
	"math"
	"strings"

	"github.com/echo404/ledger-agent/internal/llm"
)

const (
	minTemperature = 0.0
	maxTemperature = 2.0
)

// buildChatCompletionRequest 将统一的模型请求转换为 DeepSeek 兼容的非流式请求。
// 请求未指定模型时使用 defaultModel；消息为空或任一字段不合法时返回 invalid_request。
func buildChatCompletionRequest(request llm.Request, defaultModel string) (chatCompletionRequest, error) {
	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = strings.TrimSpace(defaultModel)
	}
	if model == "" {
		return chatCompletionRequest{}, invalidRequestError("模型名称不能为空")
	}
	if len(request.Messages) == 0 {
		return chatCompletionRequest{}, invalidRequestError("消息列表不能为空")
	}

	messages, err := convertMessages(request.Messages)
	if err != nil {
		return chatCompletionRequest{}, err
	}
	tools, err := convertTools(request.Tools)
	if err != nil {
		return chatCompletionRequest{}, fmt.Errorf("转换工具定义失败: %w", err)
	}
	toolChoice, err := convertToolChoice(request.ToolChoice, request.Tools)
	if err != nil {
		return chatCompletionRequest{}, fmt.Errorf("转换工具选择策略失败: %w", err)
	}
	temperature, err := copyTemperature(request.Temperature)
	if err != nil {
		return chatCompletionRequest{}, err
	}
	maxTokens, err := copyMaxTokens(request.MaxTokens)
	if err != nil {
		return chatCompletionRequest{}, err
	}

	return chatCompletionRequest{
		Model:       model,
		Messages:    messages,
		Tools:       tools,
		ToolChoice:  toolChoice,
		Temperature: temperature,
		MaxTokens:   maxTokens,
		Stream:      false,
	}, nil
}

// copyTemperature 校验并复制可选的采样温度，避免返回的请求与调用方共享指针。
func copyTemperature(value *float64) (*float64, error) {
	if value == nil {
		return nil, nil
	}
	temperature := *value
	if math.IsNaN(temperature) || math.IsInf(temperature, 0) || temperature < minTemperature || temperature > maxTemperature {
		return nil, invalidRequestError("temperature 必须在 %.1f 到 %.1f 之间", minTemperature, maxTemperature)
	}
	return &temperature, nil
}

// copyMaxTokens 校验并复制可选的最大输出 Token 数。
func copyMaxTokens(value *int) (*int, error) {
	if value == nil {
		return nil, nil
	}
	maxTokens := *value
	if maxTokens <= 0 {
		return nil, invalidRequestError("max_tokens 必须大于 0")
	}
	return &maxTokens, nil
}
