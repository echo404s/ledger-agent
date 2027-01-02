package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/echo404/ledger-agent/internal/agent"
	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/llm"
)

const (
	defaultAgentMaxTurns            = 6
	defaultAgentMaxToolCallsPerTurn = 4
	defaultAgentMaxTotalToolCalls   = 8
	defaultAgentContextMessageLimit = 20
)

var (
	// ErrMaxTurnsExceeded 表示模型调用次数已达到上限，仍没有生成最终回答。
	ErrMaxTurnsExceeded = errors.New("Agent 达到最大模型调用轮次")
	// ErrToolCallLimitExceeded 表示单轮或整个运行的工具调用次数超过上限。
	ErrToolCallLimitExceeded = errors.New("Agent 工具调用次数超过上限")
	// ErrInvalidAgentInput 表示运行输入不满足基本要求。
	ErrInvalidAgentInput = errors.New("Agent 运行输入无效")
)

// AgentConfig 限制一次 Agent 运行的模型轮次和工具调用数量。
type AgentConfig struct {
	MaxTurns            int
	MaxToolCallsPerTurn int
	MaxTotalToolCalls   int
}

// DefaultAgentConfig 返回安全的默认轮次与工具调用上限。
func DefaultAgentConfig() AgentConfig {
	return AgentConfig{
		MaxTurns:            defaultAgentMaxTurns,
		MaxToolCallsPerTurn: defaultAgentMaxToolCallsPerTurn,
		MaxTotalToolCalls:   defaultAgentMaxTotalToolCalls,
	}
}

// Validate 检查配置是否为正数且单轮上限不超过总上限。
func (c AgentConfig) Validate() error {
	if c.MaxTurns <= 0 {
		return fmt.Errorf("Agent 配置无效：MaxTurns 必须大于 0")
	}
	if c.MaxToolCallsPerTurn <= 0 {
		return fmt.Errorf("Agent 配置无效：MaxToolCallsPerTurn 必须大于 0")
	}
	if c.MaxTotalToolCalls <= 0 {
		return fmt.Errorf("Agent 配置无效：MaxTotalToolCalls 必须大于 0")
	}
	if c.MaxToolCallsPerTurn > c.MaxTotalToolCalls {
		return fmt.Errorf("Agent 配置无效：MaxToolCallsPerTurn 不能大于 MaxTotalToolCalls")
	}
	return nil
}

// AgentStopReason 描述一次 Agent 运行停止的原因。
type AgentStopReason string

const (
	AgentStopFinalAnswer  AgentStopReason = "final_answer"
	AgentStopMaxTurns     AgentStopReason = "max_turns"
	AgentStopMaxToolCalls AgentStopReason = "max_tool_calls"
	AgentStopCanceled     AgentStopReason = "canceled"
)

// AgentRunInput 是启动一次 Agent Loop 所需的输入消息与首轮工具选择策略。
type AgentRunInput struct {
	UserID         string
	ConversationID string
	Messages       []llm.Message
	ToolChoice     string
}

// AgentRunResult 保存最终回答或失败前的部分执行轨迹。
type AgentRunResult struct {
	FinalResponse llm.Response
	Messages      []llm.Message
	Turns         int
	ToolCallCount int
	StopReason    AgentStopReason
}

// AgentService 编排有限轮次模型调用和只读工具执行。
type AgentService struct {
	client        llm.Client
	registry      *agent.Registry
	dispatcher    *agent.Dispatcher
	config        AgentConfig
	proposals     *TransactionProposalService
	conversations AgentConversationRepository
	queries       SpendingQueryService
	location      *time.Location
}

// SpendingQueryService 是 query_spending 依赖的确定性统计能力。
type SpendingQueryService interface {
	QuerySpending(ctx context.Context, userID string, period biztime.Period, categoryCode string) (domain.SpendingSummary, error)
}

// AgentOption 为 AgentService 注入可选的写提议与会话能力。
type AgentOption func(*AgentService) error

// WithProposalSupport 启用 propose_transaction 路由和持久化会话入口。
func WithProposalSupport(proposals *TransactionProposalService, conversations AgentConversationRepository) AgentOption {
	return func(service *AgentService) error {
		if proposals == nil {
			return fmt.Errorf("启用写提议支持失败：交易提议服务不能为空")
		}
		if conversations == nil {
			return fmt.Errorf("启用写提议支持失败：会话仓库不能为空")
		}
		service.proposals = proposals
		service.conversations = conversations
		return nil
	}
}

// WithBusinessClock 注入业务时区，用于系统提示中的当前本地日期与时间。
func WithBusinessClock(clock *biztime.Clock) AgentOption {
	return func(service *AgentService) error {
		if clock == nil {
			return fmt.Errorf("配置 Agent 业务时区失败：业务时钟不能为空")
		}
		service.location = clock.Location()
		return nil
	}
}

// WithSpendingQuerySupport 注入 query_spending 所需的确定性报表服务。
func WithSpendingQuerySupport(queries SpendingQueryService) AgentOption {
	return func(service *AgentService) error {
		if queries == nil {
			return fmt.Errorf("启用支出查询支持失败：统计服务不能为空")
		}
		service.queries = queries
		return nil
	}
}

// NewAgentService 校验依赖与配置并构造 Agent 服务。
func NewAgentService(client llm.Client, registry *agent.Registry, dispatcher *agent.Dispatcher, config AgentConfig, options ...AgentOption) (*AgentService, error) {
	if client == nil {
		return nil, fmt.Errorf("创建 AgentService 失败：模型客户端不能为空")
	}
	if registry == nil {
		return nil, fmt.Errorf("创建 AgentService 失败：工具注册表不能为空")
	}
	if dispatcher == nil {
		return nil, fmt.Errorf("创建 AgentService 失败：工具调度器不能为空")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	instance := &AgentService{
		client:     client,
		registry:   registry,
		dispatcher: dispatcher,
		config:     config,
		location:   time.UTC,
	}
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(instance); err != nil {
			return nil, err
		}
	}
	return instance, nil
}

// Run 执行有限轮次 Agent Loop。
// Assistant 的工具调用及对应 Tool 结果会依次追加到上下文，直到模型给出最终文本或触发数量限制。
func (s *AgentService) Run(ctx context.Context, input AgentRunInput) (AgentRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	history := cloneAgentMessages(input.Messages)
	result := AgentRunResult{Messages: cloneAgentMessages(history)}
	if len(history) == 0 {
		return result, fmt.Errorf("%w：消息列表不能为空", ErrInvalidAgentInput)
	}
	initialToolChoice := strings.TrimSpace(input.ToolChoice)

	for turn := 1; turn <= s.config.MaxTurns; turn++ {
		if err := ctx.Err(); err != nil {
			result.StopReason = AgentStopCanceled
			result.Messages = cloneAgentMessages(history)
			return result, err
		}

		tools := s.registry.Definitions()
		request := llm.Request{
			Messages: cloneAgentMessages(history),
			Tools:    tools,
		}
		if turn == 1 {
			request.ToolChoice = initialToolChoice
		} else if len(tools) > 0 {
			request.ToolChoice = llm.ToolChoiceAuto
		}

		response, err := s.client.Complete(ctx, request)
		if err != nil {
			if ctx.Err() != nil {
				result.StopReason = AgentStopCanceled
				result.Messages = cloneAgentMessages(history)
				return result, ctx.Err()
			}
			result.Messages = cloneAgentMessages(history)
			return result, fmt.Errorf("模型调用失败：%w", err)
		}
		result.Turns = turn
		assistant := cloneAgentMessage(response.Message)
		assistant.Role = llm.RoleAssistant
		history = append(history, assistant)

		if len(assistant.ToolCalls) == 0 {
			response.Message = cloneAgentMessage(assistant)
			result.FinalResponse = response
			result.Messages = cloneAgentMessages(history)
			result.StopReason = AgentStopFinalAnswer
			return result, nil
		}
		if len(assistant.ToolCalls) > s.config.MaxToolCallsPerTurn {
			result.StopReason = AgentStopMaxToolCalls
			result.Messages = cloneAgentMessages(history)
			return result, fmt.Errorf("%w：本轮 %d 个调用超过上限 %d", ErrToolCallLimitExceeded, len(assistant.ToolCalls), s.config.MaxToolCallsPerTurn)
		}
		if result.ToolCallCount+len(assistant.ToolCalls) > s.config.MaxTotalToolCalls {
			result.StopReason = AgentStopMaxToolCalls
			result.Messages = cloneAgentMessages(history)
			return result, fmt.Errorf("%w：本轮调用后总数将超过上限 %d", ErrToolCallLimitExceeded, s.config.MaxTotalToolCalls)
		}

		toolResults := s.dispatchToolCalls(ctx, input.UserID, input.ConversationID, history, assistant.ToolCalls)
		for index, toolResult := range toolResults {
			history = append(history, llm.Message{
				Role:       llm.RoleTool,
				Content:    toolResult.Content,
				ToolCallID: assistant.ToolCalls[index].ID,
			})
		}
		result.ToolCallCount += len(assistant.ToolCalls)
		if err := ctx.Err(); err != nil {
			result.StopReason = AgentStopCanceled
			result.Messages = cloneAgentMessages(history)
			return result, err
		}
	}

	result.Messages = cloneAgentMessages(history)
	result.StopReason = AgentStopMaxTurns
	return result, fmt.Errorf("%w：最多允许 %d 轮模型调用", ErrMaxTurnsExceeded, s.config.MaxTurns)
}

func cloneAgentMessages(messages []llm.Message) []llm.Message {
	if messages == nil {
		return nil
	}
	cloned := make([]llm.Message, len(messages))
	for index, message := range messages {
		cloned[index] = cloneAgentMessage(message)
	}
	return cloned
}

func cloneAgentMessage(message llm.Message) llm.Message {
	cloned := message
	if message.ToolCalls != nil {
		cloned.ToolCalls = make([]llm.ToolCall, len(message.ToolCalls))
		for index, call := range message.ToolCalls {
			cloned.ToolCalls[index] = call
			if call.Arguments != nil {
				cloned.ToolCalls[index].Arguments = append(json.RawMessage(nil), call.Arguments...)
			}
		}
	}
	return cloned
}
