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
	GetAction(ctx context.Context, userID, actionID string) (domain.PendingAction, error)
	GetPendingAction(ctx context.Context, userID, conversationID string) (*domain.PendingAction, error)
	RequestEntryReversalReplacing(ctx context.Context, userID, conversationID, entryID, replaceActionID string) (domain.PendingAction, error)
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
	ConversationID  string    `json:"conversation_id"`
	EntryType       string    `json:"entry_type"`
	Amount          string    `json:"amount"`
	CategoryID      string    `json:"category_id"`
	PaymentMethodID string    `json:"payment_method_id"`
	OccurredAt      time.Time `json:"occurred_at"`
	Note            string    `json:"note"`
	ReplaceActionID string    `json:"replace_action_id"`
}

// CreateManualEntry stores a pending expense or income draft.
func (h *LedgerHandler) CreateManualEntry(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	var request createManualEntryRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, response.CodeInvalidRequest, "")
		return
	}
	action, err := h.ledger.CreateManualEntry(c.Request.Context(), service.CreateManualEntryInput{
		UserID:          user.ID,
		ConversationID:  request.ConversationID,
		EntryType:       request.EntryType,
		Amount:          request.Amount,
		CategoryID:      request.CategoryID,
		PaymentMethodID: request.PaymentMethodID,
		OccurredAt:      request.OccurredAt,
		Note:            request.Note,
		ReplaceActionID: request.ReplaceActionID,
	})
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, action)
}

// GetAction 返回当前用户指定动作的最新状态。
func (h *LedgerHandler) GetAction(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	action, err := h.ledger.GetAction(c.Request.Context(), user.ID, c.Param("id"))
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, action)
}

// GetPendingAction 返回会话中唯一有效的待确认动作，不存在时 action 为 null。
func (h *LedgerHandler) GetPendingAction(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	action, err := h.ledger.GetPendingAction(c.Request.Context(), user.ID, c.Query("conversation_id"))
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, gin.H{"action": action})
}

// ConfirmAction confirms a pending action. Repeated confirmation returns the
// same ledger entry and HTTP 200.
func (h *LedgerHandler) ConfirmAction(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	confirmation, err := h.ledger.ConfirmAction(c.Request.Context(), user.ID, c.Param("id"))
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, confirmation)
}

// CancelAction cancels a pending action without writing to the ledger.
func (h *LedgerHandler) CancelAction(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	action, err := h.ledger.CancelAction(c.Request.Context(), user.ID, c.Param("id"))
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
	case errors.Is(err, domain.ErrActionVersionConflict):
		response.Fail(c, response.CodeActionVersionConflict, "")
	case errors.Is(err, domain.ErrConversationNotFound):
		response.Fail(c, response.CodeReferenceNotFound, "")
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
