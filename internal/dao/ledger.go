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
	row := pendingActionRow{
		ID:             uuid.NewString(),
		UserID:         userID,
		ConversationID: conversationID,
		Kind:           "create_entry",
		Payload:        payload,
		Status:         string(domain.ActionPending),
		ExpiresAt:      expiresAt,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := p.db.WithContext(ctx).Create(&row).Error; err != nil {
		return domain.PendingAction{}, mapCreateActionError(err)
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
			entryRow, err := getEntryByActionID(tx, userID, action.ID)
			if err != nil {
				return err
			}
			confirmation = domain.Confirmation{Action: action, Entry: entryRow.domain()}
			return nil
		case domain.ActionPending:
			// Continue below while holding the row lock inside this transaction.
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

		var draft domain.EntryDraft
		if err := json.Unmarshal(action.Payload, &draft); err != nil {
			return fmt.Errorf("decode entry draft: %w", err)
		}
		if err := draft.Validate(); err != nil {
			return err
		}
		signedAmount, err := draft.SignedAmount()
		if err != nil {
			return err
		}

		update := tx.Model(&pendingActionRow{}).
			Where("id = ? AND user_id = ? AND status = ?", actionID, userID, domain.ActionPending).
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
			return fmt.Errorf("insert ledger entry through GORM: %w", err)
		}

		action.Status = domain.ActionConfirmed
		action.DecidedAt = &now
		action.UpdatedAt = now
		confirmation = domain.Confirmation{Action: action, Entry: entryRow.domain()}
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

func getEntryByActionID(tx *gorm.DB, userID, actionID string) (ledgerEntryRow, error) {
	var row ledgerEntryRow
	result := tx.Model(&ledgerEntryRow{}).
		Select(ledgerEntryColumns).
		Where("action_id = ? AND user_id = ?", actionID, userID).
		Order("entry_no").
		Take(&row)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return ledgerEntryRow{}, domain.ErrLedgerInconsistent
	}
	if result.Error != nil {
		return ledgerEntryRow{}, fmt.Errorf("load ledger entry through GORM: %w", result.Error)
	}
	return row, nil
}
