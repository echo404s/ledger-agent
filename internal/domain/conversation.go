package domain

import (
	"encoding/json"
	"errors"
	"time"
)

var (
	// ErrConversationNotFound 表示会话不存在或不属于当前用户。
	ErrConversationNotFound = errors.New("会话不存在")
	// ErrConversationDraftNotFound 表示当前会话没有符合条件的草稿。
	ErrConversationDraftNotFound = errors.New("会话草稿不存在")
	// ErrConversationDraftExpired 表示会话草稿已经过期。
	ErrConversationDraftExpired = errors.New("会话草稿已过期")
)

// ConversationToolCall 保存 Assistant 历史消息中的一次工具调用。
type ConversationToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ConversationMessage 是可持久化并可按顺序恢复的模型上下文消息。
type ConversationMessage struct {
	ID              string                 `json:"id"`
	ConversationID  string                 `json:"conversation_id"`
	ClientMessageID string                 `json:"client_message_id,omitempty"`
	Role            string                 `json:"role"`
	Content         string                 `json:"content"`
	ToolCalls       []ConversationToolCall `json:"tool_calls,omitempty"`
	ToolCallID      string                 `json:"tool_call_id,omitempty"`
	Sequence        int64                  `json:"sequence"`
	CreatedAt       time.Time              `json:"created_at"`
}

// ConversationDraftStatus 表示未完成澄清草稿的生命周期状态。
type ConversationDraftStatus string

const (
	// ConversationDraftCollecting 表示仍在向用户收集缺失字段。
	ConversationDraftCollecting ConversationDraftStatus = "collecting"
	// ConversationDraftCompleted 表示字段已完整并已生成待确认动作。
	ConversationDraftCompleted ConversationDraftStatus = "completed"
	// ConversationDraftCancelled 表示用户或服务明确取消了草稿。
	ConversationDraftCancelled ConversationDraftStatus = "cancelled"
	// ConversationDraftSuperseded 表示草稿被新的提议替代。
	ConversationDraftSuperseded ConversationDraftStatus = "superseded"
	// ConversationDraftExpired 表示草稿超过有效期。
	ConversationDraftExpired ConversationDraftStatus = "expired"
)

const (
	// ConversationDraftKindTransaction 表示个人交易提议草稿。
	ConversationDraftKindTransaction = "transaction"
)

// ConversationDraft 保存缺字段交易的已解析字段和仍需追问的字段名。
type ConversationDraft struct {
	ID             string                        `json:"id"`
	UserID         string                        `json:"user_id"`
	ConversationID string                        `json:"conversation_id"`
	Kind           string                        `json:"kind"`
	Payload        NormalizedTransactionProposal `json:"payload"`
	MissingFields  []string                      `json:"missing_fields"`
	Status         ConversationDraftStatus       `json:"status"`
	ExpiresAt      time.Time                     `json:"expires_at"`
	CreatedAt      time.Time                     `json:"created_at"`
	UpdatedAt      time.Time                     `json:"updated_at"`
}
