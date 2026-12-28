package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/response"
	"github.com/echo404/ledger-agent/internal/service"
)

// LedgerService is the application capability used by LedgerHandler.
type LedgerService interface {
	CreateManualEntry(ctx context.Context, input service.CreateManualEntryInput) (domain.PendingAction, error)
	ConfirmAction(ctx context.Context, userID, actionID string) (domain.Confirmation, error)
	CancelAction(ctx context.Context, userID, actionID string) (domain.PendingAction, error)
	RequestEntryReversal(ctx context.Context, userID, conversationID, entryID string) (domain.PendingAction, error)
	RequestEntryCorrection(ctx context.Context, input service.EntryCorrectionInput) (domain.PendingAction, error)
	ListEntries(ctx context.Context, filter domain.LedgerFilter) ([]domain.LedgerEntry, error)
	PeriodCategoryReport(ctx context.Context, userID string, period biztime.Period, reference time.Time) (domain.PeriodReport, error)
}

// LedgerHandler exposes manual draft creation and action decisions.
type LedgerHandler struct {
	ledger LedgerService
}

// NewLedgerHandler constructs the ledger HTTP handler.
func NewLedgerHandler(ledger LedgerService) *LedgerHandler {
	return &LedgerHandler{ledger: ledger}
}

type createManualEntryRequest struct {
	UserID          string    `json:"user_id"`
	ConversationID  string    `json:"conversation_id"`
	EntryType       string    `json:"entry_type"`
	Amount          string    `json:"amount"`
	CategoryID      string    `json:"category_id"`
	PaymentMethodID string    `json:"payment_method_id"`
	OccurredAt      time.Time `json:"occurred_at"`
	Note            string    `json:"note"`
}

type actionDecisionRequest struct {
	UserID string `json:"user_id"`
}

// CreateManualEntry stores a pending expense or income draft.
func (h *LedgerHandler) CreateManualEntry(c *gin.Context) {
	var request createManualEntryRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, response.CodeInvalidRequest, "")
		return
	}
	action, err := h.ledger.CreateManualEntry(c.Request.Context(), service.CreateManualEntryInput{
		UserID:          request.UserID,
		ConversationID:  request.ConversationID,
		EntryType:       request.EntryType,
		Amount:          request.Amount,
		CategoryID:      request.CategoryID,
		PaymentMethodID: request.PaymentMethodID,
		OccurredAt:      request.OccurredAt,
		Note:            request.Note,
	})
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, action)
}

// ConfirmAction confirms a pending action. Repeated confirmation returns the
// same ledger entry and HTTP 200.
func (h *LedgerHandler) ConfirmAction(c *gin.Context) {
	var request actionDecisionRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, response.CodeInvalidRequest, "")
		return
	}
	confirmation, err := h.ledger.ConfirmAction(c.Request.Context(), request.UserID, c.Param("id"))
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, confirmation)
}

// CancelAction cancels a pending action without writing to the ledger.
func (h *LedgerHandler) CancelAction(c *gin.Context) {
	var request actionDecisionRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, response.CodeInvalidRequest, "")
		return
	}
	action, err := h.ledger.CancelAction(c.Request.Context(), request.UserID, c.Param("id"))
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, action)
}

func writeLedgerError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		response.Fail(c, response.CodeInvalidInput, err.Error())
	case errors.Is(err, domain.ErrReferenceNotFound):
		response.Fail(c, response.CodeReferenceNotFound, "")
	case errors.Is(err, domain.ErrNotFound):
		response.Fail(c, response.CodeActionNotFound, "")
	case errors.Is(err, domain.ErrActionExpired):
		response.Fail(c, response.CodeActionExpired, "")
	case errors.Is(err, domain.ErrActionNotConfirmable):
		response.Fail(c, response.CodeActionNotConfirmable, "")
	case errors.Is(err, domain.ErrActionNotCancellable):
		response.Fail(c, response.CodeActionNotCancellable, "")
	case errors.Is(err, domain.ErrActionAlreadyPending):
		response.Fail(c, response.CodeActionAlreadyPending, "")
	case errors.Is(err, domain.ErrLedgerInconsistent):
		response.Fail(c, response.CodeLedgerInconsistent, "")
	case errors.Is(err, domain.ErrEntryNotFound):
		response.Fail(c, response.CodeEntryNotFound, "")
	case errors.Is(err, domain.ErrEntryAlreadyReversed):
		response.Fail(c, response.CodeEntryAlreadyReversed, "")
	case errors.Is(err, domain.ErrEntryNotCorrectable):
		response.Fail(c, response.CodeEntryNotCorrectable, "")
	default:
		response.Fail(c, response.CodeInternalError, "")
	}
}
