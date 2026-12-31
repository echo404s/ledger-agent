package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/echo404/ledger-agent/internal/llm"
)

const (
	defaultToolTimeout    = 5 * time.Second
	defaultMaxResultBytes = 64 * 1024
	maxErrorMessageRunes  = 512
)

// DispatcherConfig 控制单个工具调用的默认超时和最终结果大小上限。
type DispatcherConfig struct {
	DefaultTimeout time.Duration
	MaxResultBytes int64
}

// DefaultDispatcherConfig 返回适合只读查询工具的默认配置。
func DefaultDispatcherConfig() DispatcherConfig {
	return DispatcherConfig{
		DefaultTimeout: defaultToolTimeout,
		MaxResultBytes: defaultMaxResultBytes,
	}
}

// Dispatcher 负责把模型的 Tool Call 安全地分派给已注册的只读工具。
type Dispatcher struct {
	registry       *Registry
	defaultTimeout time.Duration
	maxResultBytes int64
}

// NewDispatcher 校验配置并创建只读工具调度器。
func NewDispatcher(registry *Registry, config DispatcherConfig) (*Dispatcher, error) {
	if registry == nil {
		return nil, fmt.Errorf("%w：工具注册表不能为空", ErrInvalidTool)
	}
	if config.DefaultTimeout <= 0 {
		return nil, fmt.Errorf("工具默认超时必须为正时长")
	}
	if config.MaxResultBytes <= 0 {
		return nil, fmt.Errorf("工具结果大小上限必须大于 0")
	}
	return &Dispatcher{
		registry:       registry,
		defaultTimeout: config.DefaultTimeout,
		maxResultBytes: config.MaxResultBytes,
	}, nil
}

type toolSuccessEnvelope struct {
	OK   bool            `json:"ok"`
	Data json.RawMessage `json:"data"`
}

type toolErrorEnvelope struct {
	OK    bool             `json:"ok"`
	Error toolErrorPayload `json:"error"`
}

type toolErrorPayload struct {
	Code    ToolErrorCode `json:"code"`
	Message string        `json:"message"`
}

// Dispatch 执行一次只读工具调用，并始终返回可回填给模型的结构化结果。
// 父 Context 取消、工具超时、参数错误、写工具拒绝和执行异常都会被转换为稳定错误码。
func (d *Dispatcher) Dispatch(ctx context.Context, call llm.ToolCall) (result ToolResult) {
	startedAt := time.Now()
	result.ToolCallID = call.ID
	defer func() {
		result.Duration = time.Since(startedAt)
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return contextToolError(call.ID, err)
	}

	registered, exists := d.registry.Lookup(call.Name)
	if !exists {
		return d.errorResult(call.ID, ToolErrorNotFound, fmt.Sprintf("未找到工具 %q", call.Name))
	}
	if registered.AccessMode() != AccessReadOnly {
		return d.errorResult(call.ID, ToolErrorNotAllowed, fmt.Sprintf("工具 %q 不是只读工具，禁止自动执行", call.Name))
	}
	if err := registered.Schema().Validate(call.Arguments); err != nil {
		return d.errorResult(call.ID, ToolErrorInvalidArgs, err.Error())
	}

	execCtx, cancel := context.WithTimeout(ctx, d.defaultTimeout)
	defer cancel()
	raw, executionErr, panicked := executeToolSafely(execCtx, registered.Tool(), call.Arguments)
	if panicked {
		return d.errorResult(call.ID, ToolErrorPanicked, fmt.Sprintf("工具 %q 执行时发生内部异常", call.Name))
	}
	if executionErr != nil {
		return d.executionErrorResult(ctx, execCtx, call.ID, call.Name, executionErr)
	}
	if err := ctx.Err(); err != nil {
		return contextToolError(call.ID, err)
	}
	if err := execCtx.Err(); err != nil {
		return contextToolError(call.ID, err)
	}
	if raw == nil {
		return d.errorResult(call.ID, ToolErrorExecution, fmt.Sprintf("工具 %q 未返回结果", call.Name))
	}
	if !json.Valid(raw) {
		return d.errorResult(call.ID, ToolErrorInvalidJSON, fmt.Sprintf("工具 %q 返回的内容不是合法 JSON", call.Name))
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, bytes.TrimSpace(raw)); err != nil {
		return d.errorResult(call.ID, ToolErrorInvalidJSON, fmt.Sprintf("工具 %q 返回的 JSON 无法规范化", call.Name))
	}
	content, err := json.Marshal(toolSuccessEnvelope{OK: true, Data: append(json.RawMessage(nil), compact.Bytes()...)})
	if err != nil {
		return d.errorResult(call.ID, ToolErrorExecution, fmt.Sprintf("工具 %q 的结果编码失败", call.Name))
	}
	if int64(len(content)) > d.maxResultBytes {
		return d.errorResult(call.ID, ToolErrorResultTooLarge, fmt.Sprintf("工具 %q 的结果超过 %d 字节上限", call.Name, d.maxResultBytes))
	}
	return ToolResult{ToolCallID: call.ID, Content: string(content)}
}

// DispatchAll 按模型给出的顺序依次执行工具。
// 父 Context 在批次中途结束时，剩余调用不再执行，并统一标记为取消或超时。
func (d *Dispatcher) DispatchAll(ctx context.Context, calls []llm.ToolCall) []ToolResult {
	results := make([]ToolResult, len(calls))
	if ctx == nil {
		ctx = context.Background()
	}
	for index, call := range calls {
		if err := ctx.Err(); err != nil {
			for rest := index; rest < len(calls); rest++ {
				results[rest] = contextToolError(calls[rest].ID, err)
			}
			break
		}
		results[index] = d.Dispatch(ctx, call)
	}
	return results
}

func executeToolSafely(ctx context.Context, tool Tool, arguments json.RawMessage) (raw json.RawMessage, err error, panicked bool) {
	defer func() {
		if recover() != nil {
			panicked = true
		}
	}()
	raw, err = tool.Execute(ctx, append(json.RawMessage(nil), arguments...))
	return raw, err, false
}

func (d *Dispatcher) executionErrorResult(parent, execCtx context.Context, callID, toolName string, err error) ToolResult {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(parent.Err(), context.Canceled):
		return contextToolError(callID, context.Canceled)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(execCtx.Err(), context.DeadlineExceeded), errors.Is(parent.Err(), context.DeadlineExceeded):
		return contextToolError(callID, context.DeadlineExceeded)
	default:
		return d.errorResult(callID, ToolErrorExecution, fmt.Sprintf("工具 %q 执行失败", toolName))
	}
}

func contextToolError(callID string, err error) ToolResult {
	if errors.Is(err, context.DeadlineExceeded) {
		return ToolResult{
			ToolCallID: callID,
			Content:    marshalToolError(ToolErrorTimeout, "工具调用超时"),
			IsError:    true,
			ErrorCode:  ToolErrorTimeout,
		}
	}
	return ToolResult{
		ToolCallID: callID,
		Content:    marshalToolError(ToolErrorCanceled, "工具调用已取消"),
		IsError:    true,
		ErrorCode:  ToolErrorCanceled,
	}
}

func (d *Dispatcher) errorResult(callID string, code ToolErrorCode, message string) ToolResult {
	return ToolResult{
		ToolCallID: callID,
		Content:    marshalToolError(code, message),
		IsError:    true,
		ErrorCode:  code,
	}
}

func marshalToolError(code ToolErrorCode, message string) string {
	content, err := json.Marshal(toolErrorEnvelope{
		OK: false,
		Error: toolErrorPayload{
			Code:    code,
			Message: truncateMessage(message),
		},
	})
	if err != nil {
		return `{"ok":false,"error":{"code":"tool_execution_failed","message":"工具结果编码失败"}}`
	}
	return string(content)
}

func truncateMessage(message string) string {
	if utf8.RuneCountInString(message) <= maxErrorMessageRunes {
		return message
	}
	runes := []rune(message)
	return string(runes[:maxErrorMessageRunes]) + "…"
}
