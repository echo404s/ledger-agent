package service

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/money"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// LedgerRepository is the persistence capability required by LedgerService.
type LedgerRepository interface {
	CreatePendingAction(
		ctx context.Context,
		userID string,
		conversationID string,
		draft domain.EntryDraft,
		now time.Time,
		expiresAt time.Time,
	) (domain.PendingAction, error)
	CreatePendingActionReplacing(
		ctx context.Context,
		userID string,
		conversationID string,
		draft domain.EntryDraft,
		now time.Time,
		expiresAt time.Time,
		replaceActionID string,
	) (domain.PendingAction, error)
	ConfirmAction(ctx context.Context, userID, actionID string, now time.Time) (domain.Confirmation, error)
	CancelAction(ctx context.Context, userID, actionID string, now time.Time) (domain.PendingAction, error)
	CreateCorrectionAction(
		ctx context.Context,
		userID string,
		conversationID string,
		payload domain.CorrectionDraft,
		now time.Time,
		expiresAt time.Time,
	) (domain.PendingAction, error)
	CreateCorrectionActionReplacing(
		ctx context.Context,
		userID string,
		conversationID string,
		payload domain.CorrectionDraft,
		now time.Time,
		expiresAt time.Time,
		replaceActionID string,
	) (domain.PendingAction, error)
	GetAction(ctx context.Context, userID, actionID string, now time.Time) (domain.PendingAction, error)
	GetPendingAction(ctx context.Context, userID, conversationID string, now time.Time) (*domain.PendingAction, error)
	ListEntries(ctx context.Context, filter domain.LedgerFilter) ([]domain.LedgerEntry, error)
	AggregateByCategory(ctx context.Context, userID string, start, end time.Time) ([]domain.CategoryAggregate, error)
}

// LedgerService orchestrates manual drafts and confirmation decisions.
type LedgerService struct {
	repository LedgerRepository
	clock      *biztime.Clock
	draftTTL   time.Duration
	now        func() time.Time
}

// NewLedgerService constructs the ledger use cases.
func NewLedgerService(repository LedgerRepository, clock *biztime.Clock, draftTTL time.Duration) *LedgerService {
	return &LedgerService{
		repository: repository,
		clock:      clock,
		draftTTL:   draftTTL,
		now:        time.Now,
	}
}

// CreateManualEntryInput is the validated manual-entry form submitted by a
// client. Amount is a decimal CNY string and OccurredAt defaults to now.
type CreateManualEntryInput struct {
	UserID          string
	ConversationID  string
	EntryType       string
	Amount          string
	CategoryID      string
	PaymentMethodID string
	OccurredAt      time.Time
	Note            string
	ReplaceActionID string
}

// CreateManualEntry creates a pending action. It never writes to the ledger.
func (s *LedgerService) CreateManualEntry(ctx context.Context, input CreateManualEntryInput) (domain.PendingAction, error) {
	if !validUUID(input.UserID) || !validUUID(input.ConversationID) {
		return domain.PendingAction{}, fmt.Errorf("%w: user_id and conversation_id must be UUIDs", domain.ErrInvalidInput)
	}
	if !validUUID(input.CategoryID) || !validUUID(input.PaymentMethodID) {
		return domain.PendingAction{}, fmt.Errorf("%w: category_id and payment_method_id must be UUIDs", domain.ErrInvalidInput)
	}
	if input.ReplaceActionID != "" && !validUUID(input.ReplaceActionID) {
		return domain.PendingAction{}, fmt.Errorf("%w: replace_action_id must be a UUID", domain.ErrInvalidInput)
	}
	amountMinor, err := money.ParseAmount(input.Amount)
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err)
	}
	now := s.now().UTC()
	draft := s.entryDraft(input.EntryType, amountMinor, input.CategoryID, input.PaymentMethodID, input.OccurredAt, input.Note, now)
	if err := draft.Validate(); err != nil {
		return domain.PendingAction{}, err
	}
	return s.repository.CreatePendingActionReplacing(
		ctx,
		input.UserID,
		input.ConversationID,
		draft,
		now,
		now.Add(s.draftTTL),
		input.ReplaceActionID,
	)
}

// GetAction 返回当前用户拥有的动作最新状态。
func (s *LedgerService) GetAction(ctx context.Context, userID, actionID string) (domain.PendingAction, error) {
	if !validUUID(userID) || !validUUID(actionID) {
		return domain.PendingAction{}, fmt.Errorf("%w: user_id and action_id must be UUIDs", domain.ErrInvalidInput)
	}
	return s.repository.GetAction(ctx, userID, actionID, s.now().UTC())
}

// GetPendingAction 返回会话中当前有效的待确认动作，不存在时返回 nil。
func (s *LedgerService) GetPendingAction(ctx context.Context, userID, conversationID string) (*domain.PendingAction, error) {
	if !validUUID(userID) || !validUUID(conversationID) {
		return nil, fmt.Errorf("%w: user_id and conversation_id must be UUIDs", domain.ErrInvalidInput)
	}
	return s.repository.GetPendingAction(ctx, userID, conversationID, s.now().UTC())
}

func (s *LedgerService) entryDraft(
	entryType string,
	amountMinor int64,
	categoryID string,
	paymentMethodID string,
	occurredAt time.Time,
	note string,
	now time.Time,
) domain.EntryDraft {
	if occurredAt.IsZero() {
		occurredAt = now.In(s.clock.Location())
	}
	return domain.EntryDraft{
		EntryType:       domain.EntryType(entryType),
		AmountMinor:     amountMinor,
		Currency:        "CNY",
		CategoryID:      categoryID,
		PaymentMethodID: paymentMethodID,
		OccurredAt:      occurredAt,
		Note:            note,
	}
}

// ConfirmAction confirms a pending action and returns its posted entry.
func (s *LedgerService) ConfirmAction(ctx context.Context, userID, actionID string) (domain.Confirmation, error) {
	if !validUUID(userID) || !validUUID(actionID) {
		return domain.Confirmation{}, fmt.Errorf("%w: user_id and action_id must be UUIDs", domain.ErrInvalidInput)
	}
	return s.repository.ConfirmAction(ctx, userID, actionID, s.now().UTC())
}

// CancelAction cancels a pending action without touching the ledger.
func (s *LedgerService) CancelAction(ctx context.Context, userID, actionID string) (domain.PendingAction, error) {
	if !validUUID(userID) || !validUUID(actionID) {
		return domain.PendingAction{}, fmt.Errorf("%w: user_id and action_id must be UUIDs", domain.ErrInvalidInput)
	}
	return s.repository.CancelAction(ctx, userID, actionID, s.now().UTC())
}

func validUUID(value string) bool {
	return uuidPattern.MatchString(value)
}
