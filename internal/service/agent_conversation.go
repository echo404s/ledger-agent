package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/echo404/ledger-agent/internal/agent"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/llm"
)

// AgentConversationRepository 是持久化会话入口所需的读写能力。
type AgentConversationRepository interface {
	AppendConversationMessage(ctx context.Context, userID string, message domain.ConversationMessage) (domain.ConversationMessage, error)
	ListRecentConversationMessages(ctx context.Context, userID, conversationID string, limit int) ([]domain.ConversationMessage, error)
	GetActiveDraft(ctx context.Context, userID, conversationID string, now time.Time) (*domain.ConversationDraft, error)
}

// AgentConversationInput 是继续一段持久化会话所需的最小输入。
type AgentConversationInput struct {
	UserID          string
	ConversationID  string
	ClientMessageID string
	UserMessage     string
}

// ContinueConversation 加载会话上下文和澄清草稿，保存用户消息并运行 Agent Loop。
// 只有成功完成的运行才会持久化生成的 Assistant 与 Tool 消息，避免保留不完整工具组。
func (s *AgentService) ContinueConversation(ctx context.Context, input AgentConversationInput) (AgentRunResult, error) {
	if s.conversations == nil || s.proposals == nil {
		return AgentRunResult{}, fmt.Errorf("继续会话失败：未启用写提议与会话上下文支持")
	}
	if !validUUID(input.UserID) || !validUUID(input.ConversationID) {
		return AgentRunResult{}, fmt.Errorf("%w：user_id 和 conversation_id 必须是 UUID", domain.ErrInvalidInput)
	}
	if input.ClientMessageID != "" && !validUUID(input.ClientMessageID) {
		return AgentRunResult{}, fmt.Errorf("%w：client_message_id 必须是 UUID", domain.ErrInvalidInput)
	}
	input.UserMessage = strings.TrimSpace(input.UserMessage)
	if input.UserMessage == "" {
		return AgentRunResult{}, fmt.Errorf("%w：用户消息不能为空", domain.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().UTC()

	stored, err := s.conversations.ListRecentConversationMessages(
		ctx, input.UserID, input.ConversationID, defaultAgentContextMessageLimit,
	)
	if err != nil {
		return AgentRunResult{}, err
	}
	activeDraft, err := s.conversations.GetActiveDraft(ctx, input.UserID, input.ConversationID, now)
	if err != nil {
		return AgentRunResult{}, err
	}
	savedUser, err := s.conversations.AppendConversationMessage(ctx, input.UserID, domain.ConversationMessage{
		ConversationID:  input.ConversationID,
		ClientMessageID: input.ClientMessageID,
		Role:            llm.RoleUser,
		Content:         input.UserMessage,
		CreatedAt:       now,
	})
	if err != nil {
		return AgentRunResult{}, err
	}
	if !conversationHistoryContains(stored, savedUser.ID) {
		stored = append(stored, savedUser)
	}

	history := make([]llm.Message, 0, len(stored)+1)
	history = append(history, llm.Message{
		Role:    llm.RoleSystem,
		Content: agentSystemPrompt(now, activeDraft, s.location),
	})
	for _, message := range stored {
		history = append(history, llmMessageFromConversation(message))
	}
	runInput := AgentRunInput{
		UserID:         input.UserID,
		ConversationID: input.ConversationID,
		Messages:       history,
	}
	runtimeMessages := cloneAgentMessages(history)
	result, runErr := s.Run(ctx, runInput)
	if runErr != nil {
		return result, runErr
	}
	if len(result.Messages) < len(runtimeMessages) {
		return result, fmt.Errorf("持久化会话失败：运行结果缺少初始上下文")
	}
	for _, generated := range result.Messages[len(runtimeMessages):] {
		if generated.Role != llm.RoleAssistant && generated.Role != llm.RoleTool {
			continue
		}
		conversationMessage, err := conversationMessageFromLLM(input.ConversationID, generated)
		if err != nil {
			return result, err
		}
		if _, err := s.conversations.AppendConversationMessage(ctx, input.UserID, conversationMessage); err != nil {
			return result, err
		}
	}
	return result, nil
}

// dispatchToolCalls 按工具访问模式路由只读调用与写提议调用。
func (s *AgentService) dispatchToolCalls(ctx context.Context, userID, conversationID string, messages []llm.Message, calls []llm.ToolCall) []agent.ToolResult {
	results := make([]agent.ToolResult, len(calls))
	userMessage := latestUserMessage(messages)
	for index, call := range calls {
		registered, exists := s.registry.Lookup(call.Name)
		if exists && registered.AccessMode() == agent.AccessWriteProposal {
			results[index] = s.dispatchWriteProposal(ctx, userID, conversationID, call, registered, userMessage)
			continue
		}
		if exists && call.Name == agent.ToolNameQuerySpending {
			results[index] = s.dispatchQuerySpending(ctx, userID, call, registered)
			continue
		}
		results[index] = s.dispatcher.Dispatch(ctx, call)
	}
	return results
}

func (s *AgentService) dispatchWriteProposal(
	ctx context.Context,
	userID string,
	conversationID string,
	call llm.ToolCall,
	registered agent.RegisteredTool,
	userMessage string,
) agent.ToolResult {
	if call.Name != agent.ToolNameProposeTransaction {
		return proposalToolError(call.ID, agent.ToolErrorNotAllowed, "不支持自动执行该写提议工具")
	}
	if s.proposals == nil || !validUUID(userID) || !validUUID(conversationID) {
		return proposalToolError(call.ID, agent.ToolErrorProposalUnavailable, "当前运行缺少写提议处理上下文")
	}
	if err := registered.Schema().Validate(call.Arguments); err != nil {
		return proposalToolError(call.ID, agent.ToolErrorInvalidArgs, err.Error())
	}
	var args domain.TransactionProposalArguments
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return proposalToolError(call.ID, agent.ToolErrorInvalidArgs, "交易提议参数无法解析")
	}
	result, err := s.proposals.ProposeWithMessage(ctx, userID, conversationID, args, userMessage)
	if err != nil {
		code := agent.ToolErrorExecution
		message := "交易提议处理失败"
		if errors.Is(err, domain.ErrActionAlreadyPending) ||
			errors.Is(err, domain.ErrConversationDraftExpired) ||
			errors.Is(err, domain.ErrConversationDraftNotFound) ||
			errors.Is(err, domain.ErrConversationNotFound) ||
			errors.Is(err, domain.ErrReferenceNotFound) ||
			errors.Is(err, domain.ErrInvalidInput) {
			code = agent.ToolErrorProposalRejected
			message = err.Error()
		}
		return proposalToolError(call.ID, code, message)
	}
	content, err := json.Marshal(result)
	if err != nil {
		return proposalToolError(call.ID, agent.ToolErrorExecution, "交易提议结果编码失败")
	}
	return agent.ToolResult{ToolCallID: call.ID, Content: string(content)}
}

func latestUserMessage(messages []llm.Message) string {
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role == llm.RoleUser {
			return messages[index].Content
		}
	}
	return ""
}

type proposalErrorEnvelope struct {
	OK    bool                 `json:"ok"`
	Error proposalErrorPayload `json:"error"`
}

type proposalErrorPayload struct {
	Code    agent.ToolErrorCode `json:"code"`
	Message string              `json:"message"`
}

func proposalToolError(callID string, code agent.ToolErrorCode, message string) agent.ToolResult {
	content, err := json.Marshal(proposalErrorEnvelope{
		OK:    false,
		Error: proposalErrorPayload{Code: code, Message: message},
	})
	if err != nil {
		content = []byte(`{"ok":false,"error":{"code":"proposal_execution_failed","message":"交易提议结果编码失败"}}`)
	}
	return agent.ToolResult{ToolCallID: callID, Content: string(content), IsError: true, ErrorCode: code}
}

func agentSystemPrompt(now time.Time, draft *domain.ConversationDraft, location *time.Location) string {
	if location == nil {
		location = time.UTC
	}
	localNow := now.In(location)
	var builder strings.Builder
	builder.WriteString("你是个人收支记账助手。只有当用户明确要记录一笔收入或支出时才调用 propose_transaction。")
	builder.WriteString("借款、借出、向他人借钱、垫付、代付、报销、还款、信用卡还款、提现、账户间转账、AA 垫付与回款不属于普通消费收入或支出；遇到这些表达时不要直接调用 propose_transaction。AA/垫付要先询问按总额分别记支出和回款，还是只记个人净支出；借款、还款、转账要说明当前版本暂不支持，除非用户明确要求按普通其他支出或其他收入记录。")
	builder.WriteString("亲友主动给你的红包、生活费、礼物或明确到账的钱，可以按实际用途记为其他收入等收入类型，不要因为出现“微信转给我”“支付宝转给我”就当作本人账户间转账；只有本人账户之间调拨、代垫回款或明确借款还款才按非消费交易处理。")
	builder.WriteString("金额必须来自用户原话，缺少金额时不要猜测；可以省略 amount 调用工具以获得追问结果。")
	builder.WriteString("交易日期规则：能明确换算成具体自然日时，occurred_at 使用带时区的 RFC3339 时间并省略 date_text；只确定日期而没有时段时 time_hint 使用 unspecified；只说早上、中午、下午、晚上、深夜时 time_hint 分别使用 morning、noon、afternoon、evening、night，由后端映射固定锚点；只有用户给出具体时分时才使用 exact。")
	builder.WriteString("用户只说“上周”“月底”“前几天”等无法确定具体日期的表达时，不要猜测或填写 occurred_at，应把原话放入 date_text；")
	builder.WriteString("用户完全没提日期时，occurred_at 与 date_text 都省略，由后端按业务时区使用当前时间。")
	builder.WriteString("分类口径：餐饮包括堂食、外卖、咖啡饮品和日常食品采购；购物包括衣物、数码、日用品等非食品商品；其他支出只用于确实无法归类的真实消费，不能用来兜底借款、还款或转账。")
	builder.WriteString("当用户询问今天、昨天、本周、上周、本月或上月花了多少，或询问某支出分类的消费统计时，必须先调用 query_spending，不能根据对话历史或记忆猜测金额。回答必须以工具返回的 total_expense、categories 和周期边界为准；categories 为空时明确说明该周期没有支出记录。")
	builder.WriteString("工具返回 needs_clarification 时，只向用户提出其中的问题，可以说明已记录部分信息但尚未生成待确认账单，绝不能声称已经生成待确认草稿或已经入账。")
	builder.WriteString("工具返回 pending_confirmation 时，告知用户已生成待确认草稿并请其确认，绝不能声称已经入账。")
	builder.WriteString("不要编造分类、支付方式、时间或备注。当前业务时区：")
	builder.WriteString(location.String())
	builder.WriteString("；当前业务时间：")
	builder.WriteString(localNow.Format(time.RFC3339))
	builder.WriteString("，星期")
	builder.WriteString(chineseWeekday(localNow.Weekday()))
	if draft != nil {
		payload, _ := json.Marshal(draft.Payload)
		builder.WriteString("。当前有未完成的交易草稿，已知字段：")
		builder.Write(payload)
		builder.WriteString("；缺失字段：")
		builder.WriteString(strings.Join(draft.MissingFields, ","))
		builder.WriteString("。用户补充信息后，再次调用 propose_transaction，只传本轮新增或修改的字段即可。")
	}
	return builder.String()
}

func chineseWeekday(weekday time.Weekday) string {
	return [...]string{"日", "一", "二", "三", "四", "五", "六"}[weekday]
}

func conversationHistoryContains(messages []domain.ConversationMessage, messageID string) bool {
	for _, message := range messages {
		if message.ID == messageID {
			return true
		}
	}
	return false
}

func llmMessageFromConversation(message domain.ConversationMessage) llm.Message {
	converted := llm.Message{Role: message.Role, Content: message.Content, ToolCallID: message.ToolCallID}
	if len(message.ToolCalls) > 0 {
		converted.ToolCalls = make([]llm.ToolCall, len(message.ToolCalls))
		for index, call := range message.ToolCalls {
			converted.ToolCalls[index] = llm.ToolCall{
				ID:        call.ID,
				Name:      call.Name,
				Arguments: append(json.RawMessage(nil), call.Arguments...),
			}
		}
	}
	return converted
}

func conversationMessageFromLLM(conversationID string, message llm.Message) (domain.ConversationMessage, error) {
	converted := domain.ConversationMessage{
		ConversationID: conversationID,
		Role:           message.Role,
		Content:        message.Content,
		ToolCallID:     message.ToolCallID,
		CreatedAt:      time.Now().UTC(),
	}
	if len(message.ToolCalls) > 0 {
		converted.ToolCalls = make([]domain.ConversationToolCall, len(message.ToolCalls))
		for index, call := range message.ToolCalls {
			converted.ToolCalls[index] = domain.ConversationToolCall{
				ID:        call.ID,
				Name:      call.Name,
				Arguments: append(json.RawMessage(nil), call.Arguments...),
			}
		}
	}
	if converted.Role != llm.RoleAssistant && converted.Role != llm.RoleTool {
		return domain.ConversationMessage{}, fmt.Errorf("持久化会话失败：不支持生成角色 %q", converted.Role)
	}
	return converted, nil
}
