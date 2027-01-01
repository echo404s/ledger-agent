package service

import (
	"context"
	"fmt"
	"time"

	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/money"
)

// EntryCorrectionInput describes replacing an existing ledger entry. A
// deletion is requested separately through RequestEntryReversal.
type EntryCorrectionInput struct {
	UserID          string
	ConversationID  string
	EntryID         string
	EntryType       string
	Amount          string
	CategoryID      string
	PaymentMethodID string
	OccurredAt      time.Time
	Note            string
	ReplaceActionID string
}

// RequestEntryReversal creates a pending action that will post only a reversal
// entry when confirmed. It does not change the ledger by itself.
func (s *LedgerService) RequestEntryReversal(ctx context.Context, userID, conversationID, entryID string) (domain.PendingAction, error) {
	return s.RequestEntryReversalReplacing(ctx, userID, conversationID, entryID, "")
}

// RequestEntryReversalReplacing 创建删除待确认动作，并可在新动作有效时原子替代旧草稿。
func (s *LedgerService) RequestEntryReversalReplacing(ctx context.Context, userID, conversationID, entryID, replaceActionID string) (domain.PendingAction, error) {
	if !validUUID(userID) || !validUUID(conversationID) || !validUUID(entryID) {
		return domain.PendingAction{}, fmt.Errorf("%w: user_id, conversation_id, and entry_id must be UUIDs", domain.ErrInvalidInput)
	}
	if replaceActionID != "" && !validUUID(replaceActionID) {
		return domain.PendingAction{}, fmt.Errorf("%w: replace_action_id must be a UUID", domain.ErrInvalidInput)
	}
	payload := domain.CorrectionDraft{OriginalEntryID: entryID}
	if err := payload.Validate(); err != nil {
		return domain.PendingAction{}, err
	}
	now := s.now().UTC()
	return s.repository.CreateCorrectionActionReplacing(ctx, userID, conversationID, payload, now, now.Add(s.draftTTL), replaceActionID)
}

// RequestEntryCorrection creates a pending action that will atomically post a
// reversal and a replacement entry when confirmed.
func (s *LedgerService) RequestEntryCorrection(ctx context.Context, input EntryCorrectionInput) (domain.PendingAction, error) {
	if !validUUID(input.UserID) || !validUUID(input.ConversationID) || !validUUID(input.EntryID) {
		return domain.PendingAction{}, fmt.Errorf("%w: user_id, conversation_id, and entry_id must be UUIDs", domain.ErrInvalidInput)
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
	payload := domain.CorrectionDraft{OriginalEntryID: input.EntryID, Replacement: &draft}
	return s.repository.CreateCorrectionActionReplacing(ctx, input.UserID, input.ConversationID, payload, now, now.Add(s.draftTTL), input.ReplaceActionID)
}

// ListEntries returns immutable ledger rows matching the bounded filter.
func (s *LedgerService) ListEntries(ctx context.Context, filter domain.LedgerFilter) ([]domain.LedgerEntry, error) {
	if !validUUID(filter.UserID) {
		return nil, fmt.Errorf("%w: user_id must be a UUID", domain.ErrInvalidInput)
	}
	if filter.CategoryID != "" && !validUUID(filter.CategoryID) {
		return nil, fmt.Errorf("%w: category_id must be a UUID", domain.ErrInvalidInput)
	}
	if filter.PaymentMethodID != "" && !validUUID(filter.PaymentMethodID) {
		return nil, fmt.Errorf("%w: payment_method_id must be a UUID", domain.ErrInvalidInput)
	}
	if filter.Start != nil && filter.End != nil && !filter.Start.Before(*filter.End) {
		return nil, fmt.Errorf("%w: start must be before end", domain.ErrInvalidInput)
	}
	for _, entryType := range filter.EntryTypes {
		switch entryType {
		case domain.EntryExpense, domain.EntryIncome, domain.EntryReversal:
		default:
			return nil, fmt.Errorf("%w: unsupported entry_type %q", domain.ErrInvalidInput, entryType)
		}
	}
	if filter.Limit == 0 {
		filter.Limit = 50
	}
	if filter.Limit < 1 || filter.Limit > 200 || filter.Offset < 0 {
		return nil, fmt.Errorf("%w: limit must be 1..200 and offset must not be negative", domain.ErrInvalidInput)
	}
	return s.repository.ListEntries(ctx, filter)
}

// PeriodCategoryReport resolves a named period in the configured timezone and
// aggregates signed ledger amounts by category. A zero reference uses now.
func (s *LedgerService) PeriodCategoryReport(ctx context.Context, userID string, period biztime.Period, reference time.Time) (domain.PeriodReport, error) {
	if !validUUID(userID) {
		return domain.PeriodReport{}, fmt.Errorf("%w: user_id must be a UUID", domain.ErrInvalidInput)
	}
	if reference.IsZero() {
		reference = s.now()
	}
	rangeValue, err := s.clock.Resolve(period, reference)
	if err != nil {
		return domain.PeriodReport{}, fmt.Errorf("%w: %v", domain.ErrInvalidInput, err)
	}
	categories, err := s.repository.AggregateByCategory(ctx, userID, rangeValue.Start, rangeValue.End)
	if err != nil {
		return domain.PeriodReport{}, err
	}
	report := domain.PeriodReport{
		Period:     string(period),
		Start:      rangeValue.Start,
		End:        rangeValue.End,
		Categories: categories,
	}
	if report.Categories == nil {
		report.Categories = []domain.CategoryAggregate{}
	}
	for _, category := range categories {
		switch category.CategoryKind {
		case domain.EntryExpense:
			report.ExpenseMinor -= category.AmountMinor
		case domain.EntryIncome:
			report.IncomeMinor += category.AmountMinor
		}
	}
	report.NetMinor = report.IncomeMinor - report.ExpenseMinor
	return report, nil
}
