package domain

import (
	"fmt"
	"time"
)

// ProposalStatus 表示一次交易提议归一化后的处理结果。
type ProposalStatus string

const (
	// ProposalPendingConfirmation 表示参数字段完整，可以创建待确认动作。
	ProposalPendingConfirmation ProposalStatus = "pending_confirmation"
	// ProposalNeedsClarification 表示缺少必要字段，需要向用户追问。
	ProposalNeedsClarification ProposalStatus = "needs_clarification"
	// ProposalInvalid 表示模型提供了非法字段，需要修正或重新提取。
	ProposalInvalid ProposalStatus = "invalid"
)

// TransactionProposalArguments 是 propose_transaction 工具的参数契约。
// 每个字段都允许省略，由 service 层决定默认值、追问或非法字段。
type TransactionProposalArguments struct {
	EntryType         string `json:"entry_type,omitempty"`
	Amount            string `json:"amount,omitempty"`
	CategoryCode      string `json:"category_code,omitempty"`
	PaymentMethodCode string `json:"payment_method_code,omitempty"`
	OccurredAt        string `json:"occurred_at,omitempty"`
	DateText          string `json:"date_text,omitempty"`
	TimeHint          string `json:"time_hint,omitempty"`
	Note              string `json:"note,omitempty"`
}

// NormalizedTransactionProposal 保存已解析或默认补全的交易字段。
// AmountMinor 为零表示金额仍缺失；正式待确认时该字段必须为正整数分。
type NormalizedTransactionProposal struct {
	EntryType              EntryType `json:"entry_type"`
	AmountMinor            int64     `json:"amount_minor,omitempty"`
	Currency               string    `json:"currency"`
	CategoryID             string    `json:"category_id,omitempty"`
	CategoryCode           string    `json:"category_code,omitempty"`
	CategoryName           string    `json:"category_name,omitempty"`
	PaymentMethodID        string    `json:"payment_method_id,omitempty"`
	PaymentMethodCode      string    `json:"payment_method_code,omitempty"`
	PaymentMethodName      string    `json:"payment_method_name,omitempty"`
	OccurredAt             time.Time `json:"occurred_at,omitempty"`
	TimeHint               string    `json:"time_hint,omitempty"`
	DateText               string    `json:"date_text,omitempty"`
	DateNeedsClarification bool      `json:"date_needs_clarification,omitempty"`
	Note                   string    `json:"note,omitempty"`
}

// EntryDraft 将已完整的提议转换为账本领域使用的交易草稿。
func (p NormalizedTransactionProposal) EntryDraft() (EntryDraft, error) {
	draft := EntryDraft{
		EntryType:       p.EntryType,
		AmountMinor:     p.AmountMinor,
		Currency:        p.Currency,
		CategoryID:      p.CategoryID,
		PaymentMethodID: p.PaymentMethodID,
		OccurredAt:      p.OccurredAt,
		Note:            p.Note,
	}
	if err := draft.Validate(); err != nil {
		return EntryDraft{}, fmt.Errorf("交易提议尚不能转换为账本草稿：%w", err)
	}
	return draft, nil
}

// ProposalFieldIssue 表示一个字段的值不合法。
type ProposalFieldIssue struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// TransactionProposalDecision 是参数归一化后的确定性结果，不涉及数据库写入。
type TransactionProposalDecision struct {
	Status          ProposalStatus                `json:"status"`
	Draft           NormalizedTransactionProposal `json:"draft"`
	MissingFields   []string                      `json:"missing_fields,omitempty"`
	InvalidFields   []ProposalFieldIssue          `json:"invalid_fields,omitempty"`
	DefaultsApplied []string                      `json:"defaults_applied,omitempty"`
	Question        string                        `json:"question,omitempty"`
	Summary         string                        `json:"summary,omitempty"`
}

// TransactionProposalResult 是写提议工具返回给模型的结构化结果。
// 缺字段时不会包含 ActionID；字段完整时只创建待确认动作，仍不代表已经入账。
type TransactionProposalResult struct {
	OK                       bool                          `json:"ok"`
	Status                   ProposalStatus                `json:"status"`
	ActionID                 string                        `json:"action_id,omitempty"`
	Draft                    NormalizedTransactionProposal `json:"draft"`
	MissingFields            []string                      `json:"missing_fields,omitempty"`
	InvalidFields            []ProposalFieldIssue          `json:"invalid_fields,omitempty"`
	DefaultsApplied          []string                      `json:"defaults_applied,omitempty"`
	Question                 string                        `json:"question,omitempty"`
	Summary                  string                        `json:"summary,omitempty"`
	RequiresUserConfirmation bool                          `json:"requires_user_confirmation"`
}
