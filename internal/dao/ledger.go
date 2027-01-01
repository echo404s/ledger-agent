package dao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/echo404/ledger-agent/internal/domain"
)

const pendingActionColumns = `id::text AS id, user_id::text AS user_id,
	conversation_id::text AS conversation_id, kind, payload, status,
	expires_at, decided_at, created_at, updated_at`

const ledgerEntryColumns = `id::text AS id, user_id::text AS user_id,
	action_id::text AS action_id, entry_no, entry_type, amount_minor,
	currency, category_id::text AS category_id,
	payment_method_id::text AS payment_method_id, occurred_at, note,
	reverses_entry_id::text AS reverses_entry_id, created_at`

type pendingActionRow struct {
	ID             string     `gorm:"column:id;type:uuid;primaryKey"`
	UserID         string     `gorm:"column:user_id;type:uuid"`
	ConversationID string     `gorm:"column:conversation_id;type:uuid"`
	Kind           string     `gorm:"column:kind"`
	Payload        []byte     `gorm:"column:payload;type:jsonb"`
	Status         string     `gorm:"column:status"`
	ExpiresAt      time.Time  `gorm:"column:expires_at"`
	DecidedAt      *time.Time `gorm:"column:decided_at"`
	CreatedAt      time.Time  `gorm:"column:created_at;autoCreateTime:false"`
	UpdatedAt      time.Time  `gorm:"column:updated_at;autoCreateTime:false;autoUpdateTime:false"`
}

func (pendingActionRow) TableName() string { return "pending_actions" }

func (r pendingActionRow) domain() domain.PendingAction {
	return domain.PendingAction{
		ID:             r.ID,
		UserID:         r.UserID,
		ConversationID: r.ConversationID,
		Kind:           r.Kind,
		Payload:        json.RawMessage(r.Payload),
		Status:         domain.ActionStatus(r.Status),
		ExpiresAt:      r.ExpiresAt,
		DecidedAt:      r.DecidedAt,
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      r.UpdatedAt,
	}
}

type ledgerEntryRow struct {
	ID              string    `gorm:"column:id;type:uuid;primaryKey"`
	UserID          string    `gorm:"column:user_id;type:uuid"`
	ActionID        string    `gorm:"column:action_id;type:uuid"`
	EntryNo         int16     `gorm:"column:entry_no"`
	EntryType       string    `gorm:"column:entry_type"`
	AmountMinor     int64     `gorm:"column:amount_minor"`
	Currency        string    `gorm:"column:currency;type:char(3)"`
	CategoryID      string    `gorm:"column:category_id;type:uuid"`
	PaymentMethodID string    `gorm:"column:payment_method_id;type:uuid"`
	OccurredAt      time.Time `gorm:"column:occurred_at"`
	Note            string    `gorm:"column:note"`
	ReversesEntryID *string   `gorm:"column:reverses_entry_id;type:uuid"`
	CreatedAt       time.Time `gorm:"column:created_at;autoCreateTime:false"`
}

func (ledgerEntryRow) TableName() string { return "ledger_entries" }

func (r ledgerEntryRow) domain() domain.LedgerEntry {
	return domain.LedgerEntry{
		ID:              r.ID,
		UserID:          r.UserID,
		ActionID:        r.ActionID,
		EntryNo:         r.EntryNo,
		EntryType:       domain.EntryType(r.EntryType),
		AmountMinor:     r.AmountMinor,
		Currency:        r.Currency,
		CategoryID:      r.CategoryID,
		PaymentMethodID: r.PaymentMethodID,
		OccurredAt:      r.OccurredAt,
		Note:            r.Note,
		ReversesEntryID: r.ReversesEntryID,
		CreatedAt:       r.CreatedAt,
	}
}

// CreatePendingAction stores a manual entry draft without posting to the ledger.
func (p *Postgres) CreatePendingAction(
	ctx context.Context,
	userID string,
	conversationID string,
	draft domain.EntryDraft,
	now time.Time,
	expiresAt time.Time,
) (domain.PendingAction, error) {
	payload, err := json.Marshal(draft)
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("encode pending action payload: %w", err)
	}
	return p.createPendingAction(ctx, userID, conversationID, domain.ActionKindCreateEntry, payload, now, expiresAt, "")
}

// CreatePendingActionReplacing 在 replaceActionID 匹配当前待确认动作时，
// 于同一事务内把旧动作标为 superseded 并创建新动作；空值保持不静默覆盖的语义。
func (p *Postgres) CreatePendingActionReplacing(
	ctx context.Context,
	userID string,
	conversationID string,
	draft domain.EntryDraft,
	now time.Time,
	expiresAt time.Time,
	replaceActionID string,
) (domain.PendingAction, error) {
	payload, err := json.Marshal(draft)
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("encode pending action payload: %w", err)
	}
	return p.createPendingAction(ctx, userID, conversationID, domain.ActionKindCreateEntry, payload, now, expiresAt, replaceActionID)
}

// CreateCorrectionAction stores a reversal or correction draft without
// changing the ledger. A nil replacement means deletion through reversal.
func (p *Postgres) CreateCorrectionAction(
	ctx context.Context,
	userID string,
	conversationID string,
	payload domain.CorrectionDraft,
	now time.Time,
	expiresAt time.Time,
) (domain.PendingAction, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("encode correction action payload: %w", err)
	}
	return p.createPendingAction(ctx, userID, conversationID, domain.ActionKindCorrectEntry, encoded, now, expiresAt, "")
}

// CreateCorrectionActionReplacing 创建冲正或更正草稿，并可原子替代当前会话旧草稿。
func (p *Postgres) CreateCorrectionActionReplacing(
	ctx context.Context,
	userID string,
	conversationID string,
	payload domain.CorrectionDraft,
	now time.Time,
	expiresAt time.Time,
	replaceActionID string,
) (domain.PendingAction, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("encode correction action payload: %w", err)
	}
	return p.createPendingAction(ctx, userID, conversationID, domain.ActionKindCorrectEntry, encoded, now, expiresAt, replaceActionID)
}

func (p *Postgres) createPendingAction(
	ctx context.Context,
	userID string,
	conversationID string,
	kind string,
	payload []byte,
	now time.Time,
	expiresAt time.Time,
	replaceActionID string,
) (domain.PendingAction, error) {
	now = now.UTC()
	expiresAt = expiresAt.UTC()
	row := pendingActionRow{
		ID:             uuid.NewString(),
		UserID:         userID,
		ConversationID: conversationID,
		Kind:           kind,
		Payload:        payload,
		Status:         string(domain.ActionPending),
		ExpiresAt:      expiresAt,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockConversationOwned(tx, userID, conversationID); err != nil {
			return err
		}
		var current pendingActionRow
		find := tx.Model(&pendingActionRow{}).
			Where("user_id = ? AND conversation_id = ? AND status = ?", userID, conversationID, domain.ActionPending).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Take(&current)
		switch {
		case find.Error == nil:
			if replaceActionID != "" && current.ID != replaceActionID {
				return domain.ErrActionVersionConflict
			}
			if !now.Before(current.ExpiresAt) {
				update := tx.Model(&pendingActionRow{}).
					Where("id = ? AND user_id = ? AND status = ?", current.ID, userID, domain.ActionPending).
					Updates(map[string]any{"status": domain.ActionExpired, "decided_at": now, "updated_at": now})
				if update.Error != nil {
					return fmt.Errorf("expire stale pending action: %w", update.Error)
				}
				if update.RowsAffected != 1 {
					return domain.ErrActionVersionConflict
				}
			} else {
				if replaceActionID == "" {
					return domain.ErrActionAlreadyPending
				}
				update := tx.Model(&pendingActionRow{}).
					Where("id = ? AND user_id = ? AND status = ?", current.ID, userID, domain.ActionPending).
					Updates(map[string]any{"status": domain.ActionSuperseded, "decided_at": now, "updated_at": now})
				if update.Error != nil {
					return fmt.Errorf("supersede pending action: %w", update.Error)
				}
				if update.RowsAffected != 1 {
					return domain.ErrActionVersionConflict
				}
			}
		case errors.Is(find.Error, gorm.ErrRecordNotFound):
			if replaceActionID != "" {
				return domain.ErrActionVersionConflict
			}
		default:
			return fmt.Errorf("load current pending action: %w", find.Error)
		}
		if err := tx.Create(&row).Error; err != nil {
			return mapCreateActionError(err)
		}
		return nil
	})
	if err != nil {
		return domain.PendingAction{}, err
	}
	return row.domain(), nil
}

func mapCreateActionError(err error) error {
	if errors.Is(err, gorm.ErrForeignKeyViolated) {
		return fmt.Errorf("%w: pending action references missing data", domain.ErrReferenceNotFound)
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return domain.ErrActionAlreadyPending
	}
	if errors.Is(err, gorm.ErrCheckConstraintViolated) {
		return fmt.Errorf("%w: pending action violates a database constraint", domain.ErrInvalidInput)
	}
	return fmt.Errorf("create pending action through GORM: %w", err)
}

// ConfirmAction atomically consumes a pending action and posts its ledger
// entry in one GORM transaction. Repeating confirmation returns the already
// posted entry.
func (p *Postgres) ConfirmAction(
	ctx context.Context,
	userID string,
	actionID string,
	now time.Time,
) (domain.Confirmation, error) {
	now = now.UTC()
	var confirmation domain.Confirmation
	expired := false

	err := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		actionRow, err := getActionForUpdate(tx, userID, actionID)
		if err != nil {
			return err
		}
		action := actionRow.domain()

		switch action.Status {
		case domain.ActionConfirmed:
			entries, err := getEntriesByActionID(tx, userID, action.ID)
			if err != nil {
				return err
			}
			confirmation, err = confirmationFromEntries(action, entries)
			if err != nil {
				return err
			}
			return nil
		case domain.ActionPending:
			// Continue below while holding the row lock inside this transaction.
		case domain.ActionExpired:
			return fmt.Errorf("%w: status=expired", domain.ErrActionExpired)
		default:
			return fmt.Errorf("%w: status=%s", domain.ErrActionNotConfirmable, action.Status)
		}

		if !now.Before(action.ExpiresAt) {
			if err := expireAction(tx, action.ID, action.UserID, now); err != nil {
				return err
			}
			expired = true
			return nil
		}

		switch action.Kind {
		case domain.ActionKindCreateEntry:
			confirmation, err = confirmCreateEntry(tx, action, now)
		case domain.ActionKindCorrectEntry:
			confirmation, err = confirmCorrectionEntry(tx, action, now)
		default:
			err = fmt.Errorf("unsupported pending action kind %q", action.Kind)
		}
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return domain.Confirmation{}, err
	}
	if expired {
		return domain.Confirmation{}, fmt.Errorf("%w: status=expired", domain.ErrActionExpired)
	}
	return confirmation, nil
}

// CancelAction moves a pending action to cancelled. Repeating cancellation is
// idempotent; confirmed actions can never be cancelled.
func (p *Postgres) CancelAction(
	ctx context.Context,
	userID string,
	actionID string,
	now time.Time,
) (domain.PendingAction, error) {
	now = now.UTC()
	var resultAction domain.PendingAction
	expired := false

	err := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getActionForUpdate(tx, userID, actionID)
		if err != nil {
			return err
		}
		action := row.domain()
		switch action.Status {
		case domain.ActionCancelled:
			resultAction = action
			return nil
		case domain.ActionExpired:
			return fmt.Errorf("%w: status=expired", domain.ErrActionExpired)
		case domain.ActionPending:
			if !now.Before(action.ExpiresAt) {
				if err := expireAction(tx, action.ID, action.UserID, now); err != nil {
					return err
				}
				expired = true
				return nil
			}
			update := tx.Model(&pendingActionRow{}).
				Where("id = ? AND user_id = ? AND status = ?", actionID, userID, domain.ActionPending).
				Updates(map[string]any{
					"status":     domain.ActionCancelled,
					"decided_at": now,
					"updated_at": now,
				})
			if update.Error != nil {
				return fmt.Errorf("cancel action: %w", update.Error)
			}
			if update.RowsAffected != 1 {
				return fmt.Errorf("%w: concurrent state change", domain.ErrActionNotCancellable)
			}
			action.Status = domain.ActionCancelled
			action.DecidedAt = &now
			action.UpdatedAt = now
			resultAction = action
			return nil
		default:
			return fmt.Errorf("%w: status=%s", domain.ErrActionNotCancellable, action.Status)
		}
	})
	if err != nil {
		return domain.PendingAction{}, err
	}
	if expired {
		return domain.PendingAction{}, fmt.Errorf("%w: status=expired", domain.ErrActionExpired)
	}
	return resultAction, nil
}

func getActionForUpdate(tx *gorm.DB, userID, actionID string) (pendingActionRow, error) {
	var row pendingActionRow
	result := tx.Model(&pendingActionRow{}).
		Select(pendingActionColumns).
		Where("id = ? AND user_id = ?", actionID, userID).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Take(&row)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return pendingActionRow{}, domain.ErrNotFound
	}
	if result.Error != nil {
		return pendingActionRow{}, fmt.Errorf("load pending action through GORM: %w", result.Error)
	}
	return row, nil
}

func expireAction(tx *gorm.DB, actionID, userID string, now time.Time) error {
	result := tx.Model(&pendingActionRow{}).
		Where("id = ? AND user_id = ? AND status = ?", actionID, userID, domain.ActionPending).
		Updates(map[string]any{
			"status":     domain.ActionExpired,
			"decided_at": now,
			"updated_at": now,
		})
	if result.Error != nil {
		return fmt.Errorf("expire action: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("%w: concurrent state change", domain.ErrActionNotConfirmable)
	}
	return nil
}

func confirmCreateEntry(tx *gorm.DB, action domain.PendingAction, now time.Time) (domain.Confirmation, error) {
	var draft domain.EntryDraft
	if err := json.Unmarshal(action.Payload, &draft); err != nil {
		return domain.Confirmation{}, fmt.Errorf("decode entry draft: %w", err)
	}
	if err := draft.Validate(); err != nil {
		return domain.Confirmation{}, err
	}
	signedAmount, err := draft.SignedAmount()
	if err != nil {
		return domain.Confirmation{}, err
	}
	if err := markActionConfirmed(tx, &action, now); err != nil {
		return domain.Confirmation{}, err
	}
	entryRow := ledgerEntryRow{
		ID:              uuid.NewString(),
		UserID:          action.UserID,
		ActionID:        action.ID,
		EntryNo:         1,
		EntryType:       string(draft.EntryType),
		AmountMinor:     signedAmount,
		Currency:        draft.Currency,
		CategoryID:      draft.CategoryID,
		PaymentMethodID: draft.PaymentMethodID,
		OccurredAt:      draft.OccurredAt.UTC(),
		Note:            draft.Note,
		CreatedAt:       now,
	}
	if err := tx.Create(&entryRow).Error; err != nil {
		return domain.Confirmation{}, fmt.Errorf("insert ledger entry through GORM: %w", err)
	}
	return domain.Confirmation{Action: action, Entry: entryRow.domain()}, nil
}

func confirmCorrectionEntry(tx *gorm.DB, action domain.PendingAction, now time.Time) (domain.Confirmation, error) {
	var payload domain.CorrectionDraft
	if err := json.Unmarshal(action.Payload, &payload); err != nil {
		return domain.Confirmation{}, fmt.Errorf("decode correction draft: %w", err)
	}
	if err := payload.Validate(); err != nil {
		return domain.Confirmation{}, err
	}

	original, err := getEntryForUpdate(tx, action.UserID, payload.OriginalEntryID)
	if err != nil {
		return domain.Confirmation{}, err
	}
	if original.EntryType == string(domain.EntryReversal) {
		return domain.Confirmation{}, fmt.Errorf("%w: reversal entries cannot be reversed", domain.ErrEntryNotCorrectable)
	}
	var reversedCount int64
	if err := tx.Model(&ledgerEntryRow{}).
		Where("reverses_entry_id = ?", original.ID).
		Count(&reversedCount).Error; err != nil {
		return domain.Confirmation{}, fmt.Errorf("check existing reversal through GORM: %w", err)
	}
	if reversedCount > 0 {
		return domain.Confirmation{}, domain.ErrEntryAlreadyReversed
	}

	var replacementSigned int64
	if payload.Replacement != nil {
		if err := payload.Replacement.Validate(); err != nil {
			return domain.Confirmation{}, err
		}
		replacementSigned, err = payload.Replacement.SignedAmount()
		if err != nil {
			return domain.Confirmation{}, err
		}
	}

	if err := markActionConfirmed(tx, &action, now); err != nil {
		return domain.Confirmation{}, err
	}

	// Reversal keeps the original category, payment method and occurred_at so
	// it offsets the original period. The replacement carries the new values.
	reversalRow := ledgerEntryRow{
		ID:              uuid.NewString(),
		UserID:          original.UserID,
		ActionID:        action.ID,
		EntryNo:         1,
		EntryType:       string(domain.EntryReversal),
		AmountMinor:     -original.AmountMinor,
		Currency:        original.Currency,
		CategoryID:      original.CategoryID,
		PaymentMethodID: original.PaymentMethodID,
		OccurredAt:      original.OccurredAt.UTC(),
		Note:            original.Note,
		ReversesEntryID: &original.ID,
		CreatedAt:       now,
	}
	if err := tx.Create(&reversalRow).Error; err != nil {
		return domain.Confirmation{}, fmt.Errorf("insert reversal entry through GORM: %w", err)
	}
	reversal := reversalRow.domain()
	confirmation := domain.Confirmation{Action: action, Reversal: &reversal}

	if payload.Replacement != nil {
		replacementRow := ledgerEntryRow{
			ID:              uuid.NewString(),
			UserID:          action.UserID,
			ActionID:        action.ID,
			EntryNo:         2,
			EntryType:       string(payload.Replacement.EntryType),
			AmountMinor:     replacementSigned,
			Currency:        payload.Replacement.Currency,
			CategoryID:      payload.Replacement.CategoryID,
			PaymentMethodID: payload.Replacement.PaymentMethodID,
			OccurredAt:      payload.Replacement.OccurredAt.UTC(),
			Note:            payload.Replacement.Note,
			CreatedAt:       now,
		}
		if err := tx.Create(&replacementRow).Error; err != nil {
			return domain.Confirmation{}, fmt.Errorf("insert replacement entry through GORM: %w", err)
		}
		replacement := replacementRow.domain()
		confirmation.Replacement = &replacement
	}
	return confirmation, nil
}

func markActionConfirmed(tx *gorm.DB, action *domain.PendingAction, now time.Time) error {
	update := tx.Model(&pendingActionRow{}).
		Where("id = ? AND user_id = ? AND status = ?", action.ID, action.UserID, domain.ActionPending).
		Updates(map[string]any{
			"status":     domain.ActionConfirmed,
			"decided_at": now,
			"updated_at": now,
		})
	if update.Error != nil {
		return fmt.Errorf("mark action confirmed: %w", update.Error)
	}
	if update.RowsAffected != 1 {
		return fmt.Errorf("%w: concurrent state change", domain.ErrActionNotConfirmable)
	}
	action.Status = domain.ActionConfirmed
	action.DecidedAt = &now
	action.UpdatedAt = now
	return nil
}

func getEntryForUpdate(tx *gorm.DB, userID, entryID string) (ledgerEntryRow, error) {
	var row ledgerEntryRow
	result := tx.Model(&ledgerEntryRow{}).
		Select(ledgerEntryColumns).
		Where("id = ? AND user_id = ?", entryID, userID).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Take(&row)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return ledgerEntryRow{}, domain.ErrEntryNotFound
	}
	if result.Error != nil {
		return ledgerEntryRow{}, fmt.Errorf("load ledger entry for update through GORM: %w", result.Error)
	}
	return row, nil
}

func getEntriesByActionID(tx *gorm.DB, userID, actionID string) ([]ledgerEntryRow, error) {
	var rows []ledgerEntryRow
	if err := tx.Model(&ledgerEntryRow{}).
		Select(ledgerEntryColumns).
		Where("action_id = ? AND user_id = ?", actionID, userID).
		Order("entry_no").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load ledger entries through GORM: %w", err)
	}
	if len(rows) == 0 {
		return nil, domain.ErrLedgerInconsistent
	}
	return rows, nil
}

func confirmationFromEntries(action domain.PendingAction, rows []ledgerEntryRow) (domain.Confirmation, error) {
	switch action.Kind {
	case domain.ActionKindCreateEntry:
		if len(rows) != 1 {
			return domain.Confirmation{}, fmt.Errorf("%w: create_entry posted %d entries", domain.ErrLedgerInconsistent, len(rows))
		}
		return domain.Confirmation{Action: action, Entry: rows[0].domain()}, nil
	case domain.ActionKindCorrectEntry:
		if len(rows) < 1 || len(rows) > 2 || rows[0].EntryType != string(domain.EntryReversal) {
			return domain.Confirmation{}, fmt.Errorf("%w: invalid correction entries", domain.ErrLedgerInconsistent)
		}
		reversal := rows[0].domain()
		confirmation := domain.Confirmation{Action: action, Reversal: &reversal}
		if len(rows) == 2 {
			replacement := rows[1].domain()
			confirmation.Replacement = &replacement
		}
		return confirmation, nil
	default:
		return domain.Confirmation{}, fmt.Errorf("%w: unsupported action kind %q", domain.ErrLedgerInconsistent, action.Kind)
	}
}
