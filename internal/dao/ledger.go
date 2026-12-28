package dao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/echo404/ledger-agent/internal/domain"
)

const pendingActionColumns = `id::text, user_id::text, conversation_id::text, kind,
	payload, status, expires_at, decided_at, created_at, updated_at`

const ledgerEntryColumns = `id::text, user_id::text, action_id::text, entry_no,
	entry_type, amount_minor, currency, category_id::text, payment_method_id::text,
	occurred_at, note, reverses_entry_id::text, created_at`

type rowScanner interface {
	Scan(dest ...any) error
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
	row := p.pool.QueryRow(ctx, `
		INSERT INTO pending_actions (
			id, user_id, conversation_id, kind, payload, status, expires_at, created_at, updated_at
		) VALUES (
			gen_random_uuid(), $1::uuid, $2::uuid, 'create_entry', $3::jsonb,
			'pending', $4, $5, $5
		)
		RETURNING `+pendingActionColumns,
		userID, conversationID, string(payload), expiresAt, now,
	)
	action, err := scanPendingAction(row)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case "23503":
				return domain.PendingAction{}, fmt.Errorf("%w: %s", domain.ErrReferenceNotFound, pgErr.ConstraintName)
			case "23505":
				if pgErr.ConstraintName == "pending_actions_one_pending_per_conversation_idx" {
					return domain.PendingAction{}, domain.ErrActionAlreadyPending
				}
			case "23514":
				return domain.PendingAction{}, fmt.Errorf("%w: %s", domain.ErrInvalidInput, pgErr.ConstraintName)
			}
		}
		return domain.PendingAction{}, fmt.Errorf("create pending action: %w", err)
	}
	return action, nil
}

// ConfirmAction atomically consumes a pending action and posts its ledger
// entry. Repeating confirmation returns the already posted entry.
func (p *Postgres) ConfirmAction(
	ctx context.Context,
	userID string,
	actionID string,
	now time.Time,
) (domain.Confirmation, error) {
	now = now.UTC()
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Confirmation{}, fmt.Errorf("begin confirm transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	action, err := getActionForUpdate(ctx, tx, userID, actionID)
	if err != nil {
		return domain.Confirmation{}, err
	}

	switch action.Status {
	case domain.ActionConfirmed:
		entry, err := getEntryByActionID(ctx, tx, userID, action.ID)
		if err != nil {
			return domain.Confirmation{}, err
		}
		return domain.Confirmation{Action: action, Entry: entry}, nil
	case domain.ActionPending:
		// Continue below within the row lock and transaction.
	default:
		return domain.Confirmation{}, fmt.Errorf("%w: status=%s", domain.ErrActionNotConfirmable, action.Status)
	}

	if !now.Before(action.ExpiresAt) {
		if err := expireAction(ctx, tx, action, now); err != nil {
			return domain.Confirmation{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return domain.Confirmation{}, fmt.Errorf("commit expired action: %w", err)
		}
		return domain.Confirmation{}, fmt.Errorf("%w: status=expired", domain.ErrActionExpired)
	}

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

	tag, err := tx.Exec(ctx, `
		UPDATE pending_actions
		SET status = 'confirmed', decided_at = $3, updated_at = $3
		WHERE id = $1::uuid AND user_id = $2::uuid AND status = 'pending'`,
		actionID, userID, now,
	)
	if err != nil {
		return domain.Confirmation{}, fmt.Errorf("mark action confirmed: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Confirmation{}, fmt.Errorf("%w: concurrent state change", domain.ErrActionNotConfirmable)
	}

	entry, err := scanLedgerEntry(tx.QueryRow(ctx, `
		INSERT INTO ledger_entries (
			id, user_id, action_id, entry_no, entry_type, amount_minor, currency,
			category_id, payment_method_id, occurred_at, note, reverses_entry_id, created_at
		) VALUES (
			gen_random_uuid(), $1::uuid, $2::uuid, 1, $3, $4, $5,
			$6::uuid, $7::uuid, $8, $9, NULL, $10
		)
		RETURNING `+ledgerEntryColumns,
		userID, action.ID, string(draft.EntryType), signedAmount, draft.Currency,
		draft.CategoryID, draft.PaymentMethodID, draft.OccurredAt.UTC(), draft.Note, now,
	))
	if err != nil {
		return domain.Confirmation{}, fmt.Errorf("insert ledger entry: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Confirmation{}, fmt.Errorf("commit confirmation: %w", err)
	}
	action.Status = domain.ActionConfirmed
	action.DecidedAt = &now
	action.UpdatedAt = now
	return domain.Confirmation{Action: action, Entry: entry}, nil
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
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("begin cancel transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	action, err := getActionForUpdate(ctx, tx, userID, actionID)
	if err != nil {
		return domain.PendingAction{}, err
	}
	switch action.Status {
	case domain.ActionCancelled:
		return action, nil
	case domain.ActionPending:
		if !now.Before(action.ExpiresAt) {
			if err := expireAction(ctx, tx, action, now); err != nil {
				return domain.PendingAction{}, err
			}
			if err := tx.Commit(ctx); err != nil {
				return domain.PendingAction{}, fmt.Errorf("commit expired action: %w", err)
			}
			return domain.PendingAction{}, fmt.Errorf("%w: status=expired", domain.ErrActionExpired)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE pending_actions
			SET status = 'cancelled', decided_at = $3, updated_at = $3
			WHERE id = $1::uuid AND user_id = $2::uuid AND status = 'pending'`,
			actionID, userID, now,
		); err != nil {
			return domain.PendingAction{}, fmt.Errorf("cancel action: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return domain.PendingAction{}, fmt.Errorf("commit cancellation: %w", err)
		}
		action.Status = domain.ActionCancelled
		action.DecidedAt = &now
		action.UpdatedAt = now
		return action, nil
	default:
		return domain.PendingAction{}, fmt.Errorf("%w: status=%s", domain.ErrActionNotCancellable, action.Status)
	}
}

func getActionForUpdate(ctx context.Context, tx pgx.Tx, userID, actionID string) (domain.PendingAction, error) {
	action, err := scanPendingAction(tx.QueryRow(ctx, `
		SELECT `+pendingActionColumns+`
		FROM pending_actions
		WHERE id = $1::uuid AND user_id = $2::uuid
		FOR UPDATE`, actionID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PendingAction{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("load pending action: %w", err)
	}
	return action, nil
}

func expireAction(ctx context.Context, tx pgx.Tx, action domain.PendingAction, now time.Time) error {
	if _, err := tx.Exec(ctx, `
		UPDATE pending_actions
		SET status = 'expired', decided_at = $3, updated_at = $3
		WHERE id = $1::uuid AND user_id = $2::uuid AND status = 'pending'`,
		action.ID, action.UserID, now,
	); err != nil {
		return fmt.Errorf("expire action: %w", err)
	}
	return nil
}

func getEntryByActionID(ctx context.Context, tx pgx.Tx, userID, actionID string) (domain.LedgerEntry, error) {
	entry, err := scanLedgerEntry(tx.QueryRow(ctx, `
		SELECT `+ledgerEntryColumns+`
		FROM ledger_entries
		WHERE action_id = $1::uuid AND user_id = $2::uuid
		ORDER BY entry_no
		LIMIT 1`, actionID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.LedgerEntry{}, domain.ErrLedgerInconsistent
	}
	if err != nil {
		return domain.LedgerEntry{}, fmt.Errorf("load ledger entry: %w", err)
	}
	return entry, nil
}

func scanPendingAction(row rowScanner) (domain.PendingAction, error) {
	var action domain.PendingAction
	var payload []byte
	var status string
	if err := row.Scan(
		&action.ID, &action.UserID, &action.ConversationID, &action.Kind,
		&payload, &status, &action.ExpiresAt, &action.DecidedAt,
		&action.CreatedAt, &action.UpdatedAt,
	); err != nil {
		return domain.PendingAction{}, err
	}
	action.Payload = json.RawMessage(payload)
	action.Status = domain.ActionStatus(status)
	return action, nil
}

func scanLedgerEntry(row rowScanner) (domain.LedgerEntry, error) {
	var entry domain.LedgerEntry
	var entryType string
	if err := row.Scan(
		&entry.ID, &entry.UserID, &entry.ActionID, &entry.EntryNo,
		&entryType, &entry.AmountMinor, &entry.Currency, &entry.CategoryID,
		&entry.PaymentMethodID, &entry.OccurredAt, &entry.Note,
		&entry.ReversesEntryID, &entry.CreatedAt,
	); err != nil {
		return domain.LedgerEntry{}, err
	}
	entry.EntryType = domain.EntryType(entryType)
	return entry, nil
}
