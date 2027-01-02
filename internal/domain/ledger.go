// Package domain contains business entities and invariants shared by the
// service and persistence layers.
package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// EntryType identifies how an amount affects the ledger.
type EntryType string

const (
	EntryExpense  EntryType = "expense"
	EntryIncome   EntryType = "income"
	EntryReversal EntryType = "reversal"
)

const (
	ActionKindCreateEntry  = "create_entry"
	ActionKindCorrectEntry = "correct_entry"
)

// ActionStatus is the lifecycle state of a pending user decision.
type ActionStatus string

const (
	ActionPending    ActionStatus = "pending"
	ActionConfirmed  ActionStatus = "confirmed"
	ActionCancelled  ActionStatus = "cancelled"
	ActionSuperseded ActionStatus = "superseded"
	ActionExpired    ActionStatus = "expired"
)

var (
	ErrNotFound              = errors.New("resource not found")
	ErrInvalidInput          = errors.New("invalid input")
	ErrReferenceNotFound     = errors.New("referenced resource not found")
	ErrActionNotConfirmable  = errors.New("action cannot be confirmed")
	ErrActionNotCancellable  = errors.New("action cannot be cancelled")
	ErrActionAlreadyPending  = errors.New("conversation already has a pending action")
	ErrActionVersionConflict = errors.New("action version conflict")
	ErrActionExpired         = errors.New("action has expired")
	ErrLedgerInconsistent    = errors.New("confirmed action has no ledger entry")
	ErrEntryNotFound         = errors.New("ledger entry not found")
	ErrEntryAlreadyReversed  = errors.New("ledger entry has already been reversed")
	ErrEntryNotCorrectable   = errors.New("ledger entry cannot be corrected")
)

// EntryDraft is the validated payload stored inside a create_entry action.
// AmountMinor is a positive magnitude; EntryType determines its final sign.
type EntryDraft struct {
	EntryType       EntryType `json:"entry_type"`
	AmountMinor     int64     `json:"amount_minor"`
	Currency        string    `json:"currency"`
	CategoryID      string    `json:"category_id"`
	PaymentMethodID string    `json:"payment_method_id"`
	OccurredAt      time.Time `json:"occurred_at"`
	Note            string    `json:"note"`
}

// CorrectionDraft is the payload stored inside a correct_entry action.
// A nil Replacement represents deletion through reversal only. A non-nil
// Replacement represents modification through reversal plus a new entry.
type CorrectionDraft struct {
	OriginalEntryID string      `json:"original_entry_id"`
	Replacement     *EntryDraft `json:"replacement,omitempty"`
}

// Validate checks invariants for a reversal or correction payload.
func (d CorrectionDraft) Validate() error {
	if d.OriginalEntryID == "" {
		return fmt.Errorf("%w: original_entry_id is required", ErrInvalidInput)
	}
	if d.Replacement != nil {
		if err := d.Replacement.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks invariants that must hold when a draft is created or read
// again during confirmation.
func (d EntryDraft) Validate() error {
	if d.EntryType != EntryExpense && d.EntryType != EntryIncome {
		return fmt.Errorf("%w: entry_type must be expense or income", ErrInvalidInput)
	}
	if d.AmountMinor <= 0 {
		return fmt.Errorf("%w: amount_minor must be positive", ErrInvalidInput)
	}
	if d.Currency != "CNY" {
		return fmt.Errorf("%w: currency must be CNY", ErrInvalidInput)
	}
	if d.CategoryID == "" || d.PaymentMethodID == "" {
		return fmt.Errorf("%w: category_id and payment_method_id are required", ErrInvalidInput)
	}
	if d.OccurredAt.IsZero() {
		return fmt.Errorf("%w: occurred_at is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(d.Note) > 500 {
		return fmt.Errorf("%w: note must not exceed 500 characters", ErrInvalidInput)
	}
	return nil
}

// SignedAmount converts a positive draft magnitude into the ledger sign.
func (d EntryDraft) SignedAmount() (int64, error) {
	if d.AmountMinor <= 0 {
		return 0, fmt.Errorf("%w: amount_minor must be positive", ErrInvalidInput)
	}
	switch d.EntryType {
	case EntryExpense:
		return -d.AmountMinor, nil
	case EntryIncome:
		return d.AmountMinor, nil
	default:
		return 0, fmt.Errorf("%w: unsupported entry_type %q", ErrInvalidInput, d.EntryType)
	}
}

// PendingAction is a stored proposal awaiting confirmation or cancellation.
type PendingAction struct {
	ID             string          `json:"id"`
	UserID         string          `json:"user_id"`
	ConversationID string          `json:"conversation_id"`
	Kind           string          `json:"kind"`
	Payload        json.RawMessage `json:"payload"`
	Status         ActionStatus    `json:"status"`
	ExpiresAt      time.Time       `json:"expires_at"`
	DecidedAt      *time.Time      `json:"decided_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// LedgerEntry is one immutable posted ledger row.
type LedgerEntry struct {
	ID              string    `json:"id"`
	UserID          string    `json:"user_id"`
	ActionID        string    `json:"action_id"`
	EntryNo         int16     `json:"entry_no"`
	EntryType       EntryType `json:"entry_type"`
	AmountMinor     int64     `json:"amount_minor"`
	Currency        string    `json:"currency"`
	CategoryID      string    `json:"category_id"`
	PaymentMethodID string    `json:"payment_method_id"`
	OccurredAt      time.Time `json:"occurred_at"`
	Note            string    `json:"note"`
	ReversesEntryID *string   `json:"reverses_entry_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

// Confirmation is the idempotent result returned for a confirmed action.
type Confirmation struct {
	Action      PendingAction `json:"action"`
	Entry       LedgerEntry   `json:"entry,omitzero"`
	Reversal    *LedgerEntry  `json:"reversal,omitempty"`
	Replacement *LedgerEntry  `json:"replacement,omitempty"`
}

// LedgerFilter describes bounded, read-only ledger queries.
type LedgerFilter struct {
	UserID          string
	Start           *time.Time
	End             *time.Time
	CategoryID      string
	PaymentMethodID string
	EntryTypes      []EntryType
	Limit           int
	Offset          int
}

// CategoryAggregate is a signed net total for one category in a time range.
type CategoryAggregate struct {
	CategoryID   string    `json:"category_id"`
	CategoryCode string    `json:"category_code"`
	CategoryName string    `json:"category_name"`
	CategoryKind EntryType `json:"category_kind"`
	AmountMinor  int64     `json:"amount_minor"`
	EntryCount   int64     `json:"entry_count"`
}

// PeriodReport is a period summary grouped by category. ExpenseMinor is the
// positive net amount spent, IncomeMinor is the positive net income, and
// NetMinor equals IncomeMinor minus ExpenseMinor.
type PeriodReport struct {
	Period       string              `json:"period"`
	Start        time.Time           `json:"start"`
	End          time.Time           `json:"end"`
	IncomeMinor  int64               `json:"income_minor"`
	ExpenseMinor int64               `json:"expense_minor"`
	NetMinor     int64               `json:"net_minor"`
	Categories   []CategoryAggregate `json:"categories"`
}
