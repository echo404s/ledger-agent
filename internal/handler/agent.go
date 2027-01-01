package handler

import (
	"context"
	"errors"
	"log/slog"

	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/llm"
	"github.com/echo404/ledger-agent/internal/response"
	"github.com/echo404/ledger-agent/internal/service"
)

// AgentConversationService 是智能消息入口依赖的会话能力。
type AgentConversationService interface {
	ContinueConversation(ctx context.Context, input service.AgentConversationInput) (service.AgentRunResult, error)
}

// AgentHandler 提供手机页面到 Agent 编排层的最小 HTTP 入口。
type AgentHandler struct {
	agent  AgentConversationService
	logger *slog.Logger
}

// NewAgentHandler 创建智能记账消息处理器。
func NewAgentHandler(agent AgentConversationService, logger *slog.Logger) *AgentHandler {
	return &AgentHandler{agent: agent, logger: logger}
}

type agentMessageRequest struct {
	ConversationID  string `json:"conversation_id"`
	ClientMessageID string `json:"client_message_id"`
	Text            string `json:"text"`
}

type agentMessageResponse struct {
	Reply         string `json:"reply"`
	StopReason    string `json:"stop_reason"`
	Turns         int    `json:"turns"`
	ToolCallCount int    `json:"tool_call_count"`
}

// SendMessage 保存用户消息、运行 Agent Loop，并返回安全的最小结果。
// 待确认草稿仍通过 GET /api/v1/actions/pending 获取，不在本响应中传播内部工具载荷。
func (h *AgentHandler) SendMessage(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	var request agentMessageRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, response.CodeInvalidRequest, "")
		return
	}
	result, err := h.agent.ContinueConversation(c.Request.Context(), service.AgentConversationInput{
		UserID:          user.ID,
		ConversationID:  request.ConversationID,
		ClientMessageID: request.ClientMessageID,
		UserMessage:     request.Text,
	})
	if err != nil {
		h.writeAgentError(c, err)
		return
	}
	response.OK(c, agentMessageResponse{
		Reply:         result.FinalResponse.Message.Content,
		StopReason:    string(result.StopReason),
		Turns:         result.Turns,
		ToolCallCount: result.ToolCallCount,
	})
}

func (h *AgentHandler) writeAgentError(c *gin.Context, err error) {
	if errors.Is(err, context.Canceled) {
		response.Fail(c, response.CodeRequestCanceled, "")
		return
	}
	var modelErr *llm.Error
	if errors.As(err, &modelErr) {
		if h.logger != nil {
			h.logger.Warn("智能体模型调用失败",
				"kind", modelErr.Kind,
				"provider", modelErr.Provider,
				"http_status", modelErr.HTTPStatus,
				"provider_code", modelErr.ProviderCode,
				"request_id", modelErr.RequestID,
				"retry_after_ms", modelErr.RetryAfter.Milliseconds(),
			)
		}
		switch modelErr.Kind {
		case llm.KindTimeout:
			response.Fail(c, response.CodeModelTimeout, "")
		case llm.KindRateLimited:
			response.Fail(c, response.CodeModelRateLimited, "")
		case llm.KindProtocol:
			response.Fail(c, response.CodeModelInvalidResponse, "")
		case llm.KindCanceled:
			response.Fail(c, response.CodeRequestCanceled, "")
		default:
			response.Fail(c, response.CodeModelUnavailable, "")
		}
		return
	}
	if errors.Is(err, domain.ErrInvalidInput) {
		response.Fail(c, response.CodeInvalidInput, err.Error())
		return
	}
	if errors.Is(err, domain.ErrConversationNotFound) {
		response.Fail(c, response.CodeReferenceNotFound, "")
		return
	}
	if h.logger != nil {
		h.logger.Warn("智能体消息处理失败", "category", "agent")
	}
	response.Fail(c, response.CodeAgentFailed, "")
}
