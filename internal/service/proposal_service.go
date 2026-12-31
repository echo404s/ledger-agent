package service

import (
	"context"
	"fmt"
	"time"

	"github.com/echo404/ledger-agent/internal/domain"
)

// ProposalRepository 是交易提议服务所需的最小持久化能力。
type ProposalRepository interface {
	LedgerMetadata(ctx context.Context, userID string) (domain.LedgerMetadata, error)
	GetActiveDraft(ctx context.Context, userID, conversationID string, now time.Time) (*domain.ConversationDraft, error)
	SaveCollectingDraft(ctx context.Context, draft domain.ConversationDraft, now time.Time) (domain.ConversationDraft, error)
	CompleteCollectingDraftAndCreatePendingAction(
		ctx context.Context,
		userID string,
		conversationID string,
		proposal domain.NormalizedTransactionProposal,
		now time.Time,
		actionExpiresAt time.Time,
	) (domain.PendingAction, error)
	CreatePendingAction(
		ctx context.Context,
		userID string,
		conversationID string,
		draft domain.EntryDraft,
		now time.Time,
		expiresAt time.Time,
	) (domain.PendingAction, error)
}

// TransactionProposalService 将模型参数归一化并安全落库为澄清草稿或待确认动作。
// 该服务不会确认动作，也不会写入 ledger_entries。
type TransactionProposalService struct {
	repository ProposalRepository
	normalizer *TransactionProposalNormalizer
	draftTTL   time.Duration
	actionTTL  time.Duration
	now        func() time.Time
}

// NewTransactionProposalService 创建写提议应用服务。
func NewTransactionProposalService(
	repository ProposalRepository,
	normalizer *TransactionProposalNormalizer,
	draftTTL time.Duration,
	actionTTL time.Duration,
) (*TransactionProposalService, error) {
	if repository == nil {
		return nil, fmt.Errorf("创建交易提议服务失败：持久化仓库不能为空")
	}
	if normalizer == nil {
		return nil, fmt.Errorf("创建交易提议服务失败：归一化器不能为空")
	}
	if draftTTL <= 0 || actionTTL <= 0 {
		return nil, fmt.Errorf("创建交易提议服务失败：草稿和待确认动作有效期必须为正时长")
	}
	return &TransactionProposalService{
		repository: repository,
		normalizer: normalizer,
		draftTTL:   draftTTL,
		actionTTL:  actionTTL,
		now:        time.Now,
	}, nil
}

// Propose 处理一次 propose_transaction 调用。
// 缺字段时只保存或更新 collecting 草稿；完整时直接创建待确认动作，已有草稿则在同事务内完成。
func (s *TransactionProposalService) Propose(
	ctx context.Context,
	userID string,
	conversationID string,
	args domain.TransactionProposalArguments,
) (domain.TransactionProposalResult, error) {
	if !validUUID(userID) || !validUUID(conversationID) {
		return domain.TransactionProposalResult{}, fmt.Errorf("%w：user_id 和 conversation_id 必须是 UUID", domain.ErrInvalidInput)
	}
	now := s.now().UTC()
	activeDraft, err := s.repository.GetActiveDraft(ctx, userID, conversationID, now)
	if err != nil {
		return domain.TransactionProposalResult{}, err
	}
	metadata, err := s.repository.LedgerMetadata(ctx, userID)
	if err != nil {
		return domain.TransactionProposalResult{}, err
	}
	var base *domain.NormalizedTransactionProposal
	if activeDraft != nil {
		base = &activeDraft.Payload
	}
	decision := s.normalizer.NormalizeAt(args, metadata, base, now)
	result := domain.TransactionProposalResult{
		OK:              true,
		Status:          decision.Status,
		Draft:           decision.Draft,
		MissingFields:   append([]string(nil), decision.MissingFields...),
		InvalidFields:   append([]domain.ProposalFieldIssue(nil), decision.InvalidFields...),
		DefaultsApplied: append([]string(nil), decision.DefaultsApplied...),
		Question:        decision.Question,
		Summary:         decision.Summary,
	}

	switch decision.Status {
	case domain.ProposalInvalid:
		return result, nil
	case domain.ProposalNeedsClarification:
		draft := domain.ConversationDraft{
			UserID:         userID,
			ConversationID: conversationID,
			Kind:           domain.ConversationDraftKindTransaction,
			Payload:        decision.Draft,
			MissingFields:  append([]string(nil), decision.MissingFields...),
			ExpiresAt:      now.Add(s.draftTTL),
		}
		saved, err := s.repository.SaveCollectingDraft(ctx, draft, now)
		if err != nil {
			return domain.TransactionProposalResult{}, err
		}
		result.Draft = saved.Payload
		result.MissingFields = append([]string(nil), saved.MissingFields...)
		return result, nil
	case domain.ProposalPendingConfirmation:
		var action domain.PendingAction
		if activeDraft != nil {
			action, err = s.repository.CompleteCollectingDraftAndCreatePendingAction(
				ctx, userID, conversationID, decision.Draft, now, now.Add(s.actionTTL),
			)
		} else {
			var entryDraft domain.EntryDraft
			entryDraft, err = decision.Draft.EntryDraft()
			if err == nil {
				action, err = s.repository.CreatePendingAction(
					ctx, userID, conversationID, entryDraft, now, now.Add(s.actionTTL),
				)
			}
		}
		if err != nil {
			return domain.TransactionProposalResult{}, err
		}
		result.ActionID = action.ID
		result.Summary = decision.Summary
		result.Question = ""
		result.RequiresUserConfirmation = true
		return result, nil
	default:
		return domain.TransactionProposalResult{}, fmt.Errorf("交易提议状态无效：%q", decision.Status)
	}
}
