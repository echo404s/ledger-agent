package dao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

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
	ID             string     `gorm:"column:id"`
	UserID         string     `gorm:"column:user_id"`
	ConversationID string     `gorm:"column:conversation_id"`
	Kind           string     `gorm:"column:kind"`
	Payload        []byte     `gorm:"column:payload"`
	Status         string     `gorm:"column:status"`
	ExpiresAt      time.Time  `gorm:"column:expires_at"`
	DecidedAt      *time.Time `gorm:"column:decided_at"`
	CreatedAt      time.Time  `gorm:"column:created_at"`
	UpdatedAt      time.Time  `gorm:"column:updated_at"`
}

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
	ID              string    `gorm:"column:id"`
	UserID          string    `gorm:"column:user_id"`
	ActionID        string    `gorm:"column:action_id"`
	EntryNo         int16     `gorm:"column:entry_no"`
	EntryType       string    `gorm:"column:entry_type"`
	AmountMinor     int64     `gorm:"column:amount_minor"`
	Currency        string    `gorm:"column:currency"`
	CategoryID      string    `gorm:"column:category_id"`
	PaymentMethodID string    `gorm:"column:payment_method_id"`
	OccurredAt      time.Time `gorm:"column:occurred_at"`
	Note            string    `gorm:"column:note"`
	ReversesEntryID *string   `gorm:"column:reverses_entry_id"`
	CreatedAt       time.Time `gorm:"column:created_at"`
}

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
	var row pendingActionRow
	result := p.db.WithContext(ctx).Raw(`
		INSERT INTO pending_actions (
			id, user_id, conversation_id, kind, payload, status, expires_at, created_at, updated_at
		) VALUES (
			gen_random_uuid(), CAST(? AS uuid), CAST(? AS uuid), 'create_entry',
			CAST(? AS jsonb), 'pending', ?, ?, ?
		)
		RETURNING `+pendingActionColumns,
		userID, conversationID, string(payload), expiresAt, now, now,
	).Scan(&row)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrForeignKeyViolated) {
			return domain.PendingAction{}, fmt.Errorf("%w: pending action references missing data", domain.ErrReferenceNotFound)
		}
		if errors.Is(result.Error, gorm.ErrDuplicatedKey) {
			return domain.PendingAction{}, domain.ErrActionAlreadyPending
		}
		if errors.Is(result.Error, gorm.ErrCheckConstraintViolated) {
			return domain.PendingAction{}, fmt.Errorf("%w: pending action violates a database constraint", domain.ErrInvalidInput)
		}
		return domain.PendingAction{}, fmt.Errorf("create pending action through GORM: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return domain.PendingAction{}, fmt.Errorf("create pending action: affected %d rows", result.RowsAffected)
	}
	return row.domain(), nil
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

		update := tx.Exec(`
			UPDATE pending_actions
			SET status = 'confirmed', decided_at = ?, updated_at = ?
			WHERE id = CAST(? AS uuid) AND user_id = CAST(? AS uuid) AND status = 'pending'`,
			now, now, actionID, userID,
		)
		if update.Error != nil {
			return fmt.Errorf("mark action confirmed: %w", update.Error)
		}
		if update.RowsAffected != 1 {
			return fmt.Errorf("%w: concurrent state change", domain.ErrActionNotConfirmable)
		}

		var entryRow ledgerEntryRow
		insert := tx.Raw(`
			INSERT INTO ledger_entries (
				id, user_id, action_id, entry_no, entry_type, amount_minor, currency,
				category_id, payment_method_id, occurred_at, note, reverses_entry_id, created_at
			) VALUES (
				gen_random_uuid(), CAST(? AS uuid), CAST(? AS uuid), 1, ?, ?, ?,
				CAST(? AS uuid), CAST(? AS uuid), ?, ?, NULL, ?
			)
			RETURNING `+ledgerEntryColumns,
			action.UserID, action.ID, string(draft.EntryType), signedAmount, draft.Currency,
			draft.CategoryID, draft.PaymentMethodID, draft.OccurredAt.UTC(), draft.Note, now,
		).Scan(&entryRow)
		if insert.Error != nil {
			return fmt.Errorf("insert ledger entry through GORM: %w", insert.Error)
		}
		if insert.RowsAffected != 1 {
			return fmt.Errorf("insert ledger entry: affected %d rows", insert.RowsAffected)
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
			update := tx.Exec(`
				UPDATE pending_actions
				SET status = 'cancelled', decided_at = ?, updated_at = ?
				WHERE id = CAST(? AS uuid) AND user_id = CAST(? AS uuid) AND status = 'pending'`,
				now, now, actionID, userID,
			)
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
	result := tx.Raw(`
		SELECT `+pendingActionColumns+`
		FROM pending_actions
		WHERE id = CAST(? AS uuid) AND user_id = CAST(? AS uuid)
		FOR UPDATE`, actionID, userID).Scan(&row)
	if result.Error != nil {
		return pendingActionRow{}, fmt.Errorf("load pending action through GORM: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return pendingActionRow{}, domain.ErrNotFound
	}
	return row, nil
}

func expireAction(tx *gorm.DB, actionID, userID string, now time.Time) error {
	result := tx.Exec(`
		UPDATE pending_actions
		SET status = 'expired', decided_at = ?, updated_at = ?
		WHERE id = CAST(? AS uuid) AND user_id = CAST(? AS uuid) AND status = 'pending'`,
		now, now, actionID, userID,
	)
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
	result := tx.Raw(`
		SELECT `+ledgerEntryColumns+`
		FROM ledger_entries
		WHERE action_id = CAST(? AS uuid) AND user_id = CAST(? AS uuid)
		ORDER BY entry_no
		LIMIT 1`, actionID, userID).Scan(&row)
	if result.Error != nil {
		return ledgerEntryRow{}, fmt.Errorf("load ledger entry through GORM: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return ledgerEntryRow{}, domain.ErrLedgerInconsistent
	}
	return row, nil
}
