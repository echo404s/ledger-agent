// Package fake 提供不访问网络的脚本化模型客户端，用于离线开发与编排联调。
package fake

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/echo404/ledger-agent/internal/llm"
)

const providerName = "fake"

// Step 描述一次假模型调用的预设结果。
// Err 非空时返回该错误并忽略 Response；Delay 大于零时先等待指定时长，等待期间尊重 Context。
type Step struct {
	Delay    time.Duration
	Response llm.Response
	Err      error
}

// Client 是 llm.Client 的确定性内存实现。
// 每次调用按顺序消费一个 Step，并记录调用方传入的 Request 快照。
type Client struct {
	mu       sync.Mutex
	steps    []Step
	next     int
	requests []llm.Request
}

var _ llm.Client = (*Client)(nil)

// New 使用给定步骤创建假模型，步骤会被深拷贝，之后修改原始切片不会影响客户端。
func New(steps ...Step) *Client {
	return &Client{steps: cloneSteps(steps)}
}

// Text 创建一条普通 Assistant 文本响应步骤。
func Text(content string) Step {
	return Step{Response: llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: content},
		FinishReason: llm.FinishReason{
			Reason: llm.FinishReasonStop,
			Raw:    llm.FinishReasonStop,
		},
	}}
}

// ToolCalls 创建一条 Assistant 工具调用响应步骤。
func ToolCalls(calls ...llm.ToolCall) Step {
	return Step{Response: llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: cloneToolCalls(calls)},
		FinishReason: llm.FinishReason{
			Reason: llm.FinishReasonToolCalls,
			Raw:    llm.FinishReasonToolCalls,
		},
	}}
}

// Failure 创建一条返回预置错误的步骤。
func Failure(err error) Step {
	return Step{Err: err}
}

// WithDelay 为已有步骤设置延迟，不修改传入步骤内部保存的切片数据。
func WithDelay(delay time.Duration, step Step) Step {
	step.Delay = delay
	step.Response = cloneResponse(step.Response)
	return step
}

// Complete 消费下一个脚本步骤。
// 调用开始前 Context 已结束时不消费步骤、不记录请求；等待延迟期间结束时会记录请求并返回对应错误种类。
func (c *Client) Complete(ctx context.Context, request llm.Request) (llm.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return llm.Response{}, contextError(err)
	}

	c.mu.Lock()
	c.requests = append(c.requests, cloneRequest(request))
	if c.next >= len(c.steps) {
		c.mu.Unlock()
		return llm.Response{}, llm.NewError(llm.KindProtocol, providerName, "假模型脚本已耗尽", nil)
	}
	step := c.steps[c.next]
	c.next++
	c.mu.Unlock()

	if step.Delay > 0 {
		timer := time.NewTimer(step.Delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return llm.Response{}, contextError(ctx.Err())
		case <-timer.C:
		}
	}
	if step.Err != nil {
		return llm.Response{}, step.Err
	}
	return cloneResponse(step.Response), nil
}

// Requests 返回已记录请求的深拷贝快照，调用方修改返回值不会影响内部记录。
func (c *Client) Requests() []llm.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	requests := make([]llm.Request, len(c.requests))
	for i := range c.requests {
		requests[i] = cloneRequest(c.requests[i])
	}
	return requests
}

// Remaining 返回尚未消费的步骤数量。
func (c *Client) Remaining() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.steps) - c.next
}

// Reset 替换脚本并清空已记录请求，便于同一客户端重复使用。
func (c *Client) Reset(steps ...Step) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.steps = cloneSteps(steps)
	c.next = 0
	c.requests = nil
}

func contextError(err error) *llm.Error {
	if errors.Is(err, context.Canceled) {
		return llm.NewError(llm.KindCanceled, providerName, "假模型调用已取消", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return llm.NewError(llm.KindTimeout, providerName, "假模型调用超时", err)
	}
	return llm.NewError(llm.KindUnknown, providerName, "假模型调用上下文异常", err)
}

func cloneSteps(steps []Step) []Step {
	cloned := make([]Step, len(steps))
	for i, step := range steps {
		cloned[i] = step
		cloned[i].Response = cloneResponse(step.Response)
	}
	return cloned
}

func cloneResponse(response llm.Response) llm.Response {
	cloned := response
	cloned.Message = cloneMessage(response.Message)
	return cloned
}

func cloneMessage(message llm.Message) llm.Message {
	cloned := message
	cloned.ToolCalls = cloneToolCalls(message.ToolCalls)
	return cloned
}

func cloneToolCalls(calls []llm.ToolCall) []llm.ToolCall {
	if calls == nil {
		return nil
	}
	cloned := make([]llm.ToolCall, len(calls))
	for i, call := range calls {
		cloned[i] = call
		cloned[i].Arguments = cloneRawMessage(call.Arguments)
	}
	return cloned
}

func cloneRequest(request llm.Request) llm.Request {
	cloned := request
	if request.Messages != nil {
		cloned.Messages = make([]llm.Message, len(request.Messages))
		for i, message := range request.Messages {
			cloned.Messages[i] = cloneMessage(message)
		}
	}
	if request.Tools != nil {
		cloned.Tools = make([]llm.ToolDefinition, len(request.Tools))
		for i, tool := range request.Tools {
			cloned.Tools[i] = tool
			cloned.Tools[i].Parameters = cloneRawMessage(tool.Parameters)
		}
	}
	if request.Temperature != nil {
		value := *request.Temperature
		cloned.Temperature = &value
	}
	if request.MaxTokens != nil {
		value := *request.MaxTokens
		cloned.MaxTokens = &value
	}
	return cloned
}

func cloneRawMessage(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}
