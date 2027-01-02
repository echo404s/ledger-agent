package service

import (
	"context"
	"fmt"
	"strings"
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
	return s.ProposeWithMessage(ctx, userID, conversationID, args, "")
}

// ProposeWithMessage 在归一化前检查用户原始表达，对不属于普通收支的请求先追问口径。
func (s *TransactionProposalService) ProposeWithMessage(
	ctx context.Context,
	userID string,
	conversationID string,
	args domain.TransactionProposalArguments,
	userMessage string,
) (domain.TransactionProposalResult, error) {
	if !validUUID(userID) || !validUUID(conversationID) {
		return domain.TransactionProposalResult{}, fmt.Errorf("%w：user_id 和 conversation_id 必须是 UUID", domain.ErrInvalidInput)
	}
	if question, blocked := nonConsumptionClarification(userMessage); blocked {
		return domain.TransactionProposalResult{
			OK:       true,
			Status:   domain.ProposalNeedsClarification,
			Question: question,
		}, nil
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

// nonConsumptionClarification 对借款、垫付、报销、还款、转账和 AA 回款进行保守拦截。
// 这里只判断高风险原始表达，不根据模型生成的 note 猜测，避免模型漏写或改写备注后绕过。
func nonConsumptionClarification(text string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(text))
	if normalized == "" {
		return "", false
	}
	if strings.Contains(normalized, "aa") && containsAny(normalized, "付", "转", "回款", "垫") {
		return "这笔涉及 AA 或垫付回款。请确认是按总额分别记录支出与回款，还是只记录个人净支出；确认口径前不会生成待确认草稿。", true
	}
	keywords := []string{"借给", "借出", "借钱给", "向朋友借", "向别人借", "垫付", "代付", "代垫", "报销", "还款", "还信用卡", "信用卡还款", "提现", "转到微信", "转到支付宝", "转到银行卡", "从银行卡转", "从微信转"}
	if containsAny(normalized, keywords...) {
		return "这属于借款、还款、报销、垫付或账户转账，不是普通消费收支。当前版本不能直接按支出或收入记录；如果确实希望按普通其他支出或其他收入记账，请明确说明。", true
	}
	return "", false
}

func containsAny(text string, values ...string) bool {
	for _, value := range values {
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}
