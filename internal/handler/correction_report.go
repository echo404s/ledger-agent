package handler

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/response"
	"github.com/echo404/ledger-agent/internal/service"
)

type createEntryActionRequest struct {
	ConversationID  string `json:"conversation_id"`
	ReplaceActionID string `json:"replace_action_id"`
}

type correctEntryActionRequest struct {
	ConversationID  string    `json:"conversation_id"`
	EntryType       string    `json:"entry_type"`
	Amount          string    `json:"amount"`
	CategoryID      string    `json:"category_id"`
	PaymentMethodID string    `json:"payment_method_id"`
	OccurredAt      time.Time `json:"occurred_at"`
	Note            string    `json:"note"`
	ReplaceActionID string    `json:"replace_action_id"`
}

// RequestEntryReversal creates a pending action for deleting an entry through
// a reversal. The ledger changes only after the action is confirmed.
func (h *LedgerHandler) RequestEntryReversal(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	var request createEntryActionRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, response.CodeInvalidRequest, "")
		return
	}
	action, err := h.ledger.RequestEntryReversalReplacing(c.Request.Context(), user.ID, request.ConversationID, c.Param("id"), request.ReplaceActionID)
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, action)
}

// RequestEntryCorrection creates a pending action for modifying an entry. The
// confirmation transaction posts both reversal and replacement entries.
func (h *LedgerHandler) RequestEntryCorrection(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	var request correctEntryActionRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Fail(c, response.CodeInvalidRequest, "")
		return
	}
	action, err := h.ledger.RequestEntryCorrection(c.Request.Context(), service.EntryCorrectionInput{
		UserID:          user.ID,
		ConversationID:  request.ConversationID,
		EntryID:         c.Param("id"),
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

// ListEntries returns immutable ledger rows filtered by user, time, category,
// payment method, and entry type.
func (h *LedgerHandler) ListEntries(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	filter := domain.LedgerFilter{
		UserID:          user.ID,
		CategoryID:      c.Query("category_id"),
		PaymentMethodID: c.Query("payment_method_id"),
	}
	var err error
	if filter.Start, err = parseOptionalRFC3339(c.Query("start")); err != nil {
		response.Fail(c, response.CodeInvalidInput, "start must be RFC3339")
		return
	}
	if filter.End, err = parseOptionalRFC3339(c.Query("end")); err != nil {
		response.Fail(c, response.CodeInvalidInput, "end must be RFC3339")
		return
	}
	for _, value := range c.QueryArray("entry_type") {
		for _, raw := range strings.Split(value, ",") {
			if raw = strings.TrimSpace(raw); raw != "" {
				filter.EntryTypes = append(filter.EntryTypes, domain.EntryType(raw))
			}
		}
	}
	if raw := c.Query("limit"); raw != "" {
		if filter.Limit, err = strconv.Atoi(raw); err != nil {
			response.Fail(c, response.CodeInvalidInput, "limit must be an integer")
			return
		}
	}
	if raw := c.Query("offset"); raw != "" {
		if filter.Offset, err = strconv.Atoi(raw); err != nil {
			response.Fail(c, response.CodeInvalidInput, "offset must be an integer")
			return
		}
	}
	entries, err := h.ledger.ListEntries(c.Request.Context(), filter)
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, entries)
}

// PeriodCategoryReport returns signed category totals and income/expense
// summaries for a named business period.
func (h *LedgerHandler) PeriodCategoryReport(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		response.Fail(c, response.CodeUnauthorized, "")
		return
	}
	reference, err := parseOptionalRFC3339(c.Query("reference"))
	if err != nil {
		response.Fail(c, response.CodeInvalidInput, "reference must be RFC3339")
		return
	}
	var referenceTime time.Time
	if reference != nil {
		referenceTime = *reference
	}
	report, err := h.ledger.PeriodCategoryReport(
		c.Request.Context(),
		user.ID,
		biztime.Period(c.Query("period")),
		referenceTime,
	)
	if err != nil {
		writeLedgerError(c, err)
		return
	}
	response.OK(c, report)
}

func parseOptionalRFC3339(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("parse RFC3339: %w", err)
	}
	return &parsed, nil
}
