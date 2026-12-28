package dao

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/service"
)

func addCategory(t *testing.T, database *Postgres, ctx context.Context, userID, code, name, kind string) string {
	t.Helper()
	categoryID := uuid.NewString()
	if err := database.db.WithContext(ctx).Table("categories").Create(map[string]any{
		"id":      categoryID,
		"user_id": userID,
		"code":    code,
		"name":    name,
		"kind":    kind,
	}).Error; err != nil {
		t.Fatalf("insert category %s: %v", code, err)
	}
	return categoryID
}

func postManualEntry(
	t *testing.T,
	svc *service.LedgerService,
	ctx context.Context,
	fixture ledgerFixture,
	entryType, amount, categoryID string,
	occurredAt time.Time,
	note string,
) domain.LedgerEntry {
	t.Helper()
	action, err := svc.CreateManualEntry(ctx, service.CreateManualEntryInput{
		UserID:          fixture.userID,
		ConversationID:  fixture.conversationID,
		EntryType:       entryType,
		Amount:          amount,
		CategoryID:      categoryID,
		PaymentMethodID: fixture.paymentMethodID,
		OccurredAt:      occurredAt,
		Note:            note,
	})
	if err != nil {
		t.Fatalf("CreateManualEntry(%s): %v", note, err)
	}
	confirmation, err := svc.ConfirmAction(ctx, fixture.userID, action.ID)
	if err != nil {
		t.Fatalf("confirm manual entry(%s): %v", note, err)
	}
	return confirmation.Entry
}

func categoryTotals(report domain.PeriodReport) map[string]domain.CategoryAggregate {
	result := make(map[string]domain.CategoryAggregate, len(report.Categories))
	for _, category := range report.Categories {
		result[category.CategoryName] = category
	}
	return result
}

func TestDeleteThroughReversalNetsToZero(t *testing.T) {
	database, ctx := openAcceptanceDB(t)
	svc := newLedgerService(t, database)
	fixture := seedLedgerFixture(t, database, ctx)
	location, _ := time.LoadLocation("Asia/Shanghai")
	occurredAt := time.Date(2026, 1, 15, 12, 30, 0, 0, location)
	original := postManualEntry(t, svc, ctx, fixture, "expense", "100.00", fixture.categoryID, occurredAt, "原午餐")

	deleteAction, err := svc.RequestEntryReversal(ctx, fixture.userID, fixture.conversationID, original.ID)
	if err != nil {
		t.Fatalf("RequestEntryReversal: %v", err)
	}
	if deleteAction.Kind != domain.ActionKindCorrectEntry || deleteAction.Status != domain.ActionPending {
		t.Fatalf("delete action = kind %s status %s", deleteAction.Kind, deleteAction.Status)
	}
	before, err := svc.ListEntries(ctx, domain.LedgerFilter{UserID: fixture.userID, Limit: 20})
	if err != nil || len(before) != 1 {
		t.Fatalf("entries before confirmation = %d, err %v; want 1", len(before), err)
	}

	confirmation, err := svc.ConfirmAction(ctx, fixture.userID, deleteAction.ID)
	if err != nil {
		t.Fatalf("confirm reversal: %v", err)
	}
	if confirmation.Reversal == nil || confirmation.Replacement != nil {
		t.Fatalf("delete confirmation = %+v, want reversal only", confirmation)
	}
	reversal := confirmation.Reversal
	if reversal.EntryType != domain.EntryReversal || reversal.AmountMinor != 10000 {
		t.Fatalf("reversal = type %s amount %d, want reversal +10000", reversal.EntryType, reversal.AmountMinor)
	}
	if reversal.ReversesEntryID == nil || *reversal.ReversesEntryID != original.ID {
		t.Fatalf("reversal target = %v, want %s", reversal.ReversesEntryID, original.ID)
	}
	if reversal.CategoryID != original.CategoryID || reversal.PaymentMethodID != original.PaymentMethodID || !reversal.OccurredAt.Equal(original.OccurredAt) {
		t.Fatalf("reversal did not preserve original reporting dimensions: %+v", reversal)
	}

	repeated, err := svc.ConfirmAction(ctx, fixture.userID, deleteAction.ID)
	if err != nil {
		t.Fatalf("repeat reversal confirm: %v", err)
	}
	if repeated.Reversal == nil || repeated.Reversal.ID != reversal.ID || repeated.Replacement != nil {
		t.Fatal("repeated confirmation returned different reversal result")
	}
	entries, err := svc.ListEntries(ctx, domain.LedgerFilter{UserID: fixture.userID, Limit: 20})
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries after delete = %d, err %v; want original plus reversal", len(entries), err)
	}
	january, err := svc.PeriodCategoryReport(ctx, fixture.userID, biztime.ThisMonth, time.Date(2026, 1, 20, 12, 0, 0, 0, location))
	if err != nil {
		t.Fatalf("January report: %v", err)
	}
	if january.IncomeMinor != 0 || january.ExpenseMinor != 0 || january.NetMinor != 0 {
		t.Fatalf("January totals after delete = income %d expense %d net %d, want all zero", january.IncomeMinor, january.ExpenseMinor, january.NetMinor)
	}
	if food := categoryTotals(january)["餐饮"]; food.AmountMinor != 0 || food.EntryCount != 2 {
		t.Fatalf("餐饮 aggregate = %+v, want net 0 from 2 entries", food)
	}

	secondDelete, err := svc.RequestEntryReversal(ctx, fixture.userID, fixture.conversationID, original.ID)
	if err != nil {
		t.Fatalf("request second reversal: %v", err)
	}
	if _, err := svc.ConfirmAction(ctx, fixture.userID, secondDelete.ID); !errors.Is(err, domain.ErrEntryAlreadyReversed) {
		t.Fatalf("second reversal error = %v, want ErrEntryAlreadyReversed", err)
	}
}

func TestModifyEntryPostsReversalAndReplacementAtomically(t *testing.T) {
	database, ctx := openAcceptanceDB(t)
	svc := newLedgerService(t, database)
	fixture := seedLedgerFixture(t, database, ctx)
	location, _ := time.LoadLocation("Asia/Shanghai")
	transportID := addCategory(t, database, ctx, fixture.userID, "transport", "交通", "expense")
	original := postManualEntry(t, svc, ctx, fixture, "expense", "50.00", fixture.categoryID, time.Date(2026, 1, 12, 8, 0, 0, 0, location), "原交通费")

	correctAction, err := svc.RequestEntryCorrection(ctx, service.EntryCorrectionInput{
		UserID:          fixture.userID,
		ConversationID:  fixture.conversationID,
		EntryID:         original.ID,
		EntryType:       "expense",
		Amount:          "80.00",
		CategoryID:      transportID,
		PaymentMethodID: fixture.paymentMethodID,
		OccurredAt:      time.Date(2026, 1, 20, 9, 0, 0, 0, location),
		Note:            "更正交通费",
	})
	if err != nil {
		t.Fatalf("RequestEntryCorrection: %v", err)
	}
	confirmation, err := svc.ConfirmAction(ctx, fixture.userID, correctAction.ID)
	if err != nil {
		t.Fatalf("confirm correction: %v", err)
	}
	if confirmation.Reversal == nil || confirmation.Replacement == nil {
		t.Fatal("modify confirmation must include reversal and replacement")
	}
	if confirmation.Reversal.AmountMinor != 5000 || confirmation.Reversal.ReversesEntryID == nil || *confirmation.Reversal.ReversesEntryID != original.ID {
		t.Fatalf("unexpected reversal: %+v", confirmation.Reversal)
	}
	if confirmation.Replacement.AmountMinor != -8000 || confirmation.Replacement.CategoryID != transportID {
		t.Fatalf("unexpected replacement: %+v", confirmation.Replacement)
	}

	repeated, err := svc.ConfirmAction(ctx, fixture.userID, correctAction.ID)
	if err != nil {
		t.Fatalf("repeat correction confirm: %v", err)
	}
	if repeated.Reversal == nil || repeated.Replacement == nil || repeated.Reversal.ID != confirmation.Reversal.ID || repeated.Replacement.ID != confirmation.Replacement.ID {
		t.Fatal("repeated confirmation returned different correction entries")
	}
	entries, err := svc.ListEntries(ctx, domain.LedgerFilter{UserID: fixture.userID, Limit: 20})
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries after modification = %d, err %v; want original, reversal, replacement", len(entries), err)
	}
	january, err := svc.PeriodCategoryReport(ctx, fixture.userID, biztime.ThisMonth, time.Date(2026, 1, 25, 12, 0, 0, 0, location))
	if err != nil {
		t.Fatalf("January report: %v", err)
	}
	if january.IncomeMinor != 0 || january.ExpenseMinor != 8000 || january.NetMinor != -8000 {
		t.Fatalf("January totals = income %d expense %d net %d, want 0/8000/-8000", january.IncomeMinor, january.ExpenseMinor, january.NetMinor)
	}
	byName := categoryTotals(january)
	if food := byName["餐饮"]; food.AmountMinor != 0 || food.EntryCount != 2 {
		t.Fatalf("餐饮 aggregate = %+v, want zero after reversal", food)
	}
	if transport := byName["交通"]; transport.AmountMinor != -8000 || transport.EntryCount != 1 {
		t.Fatalf("交通 aggregate = %+v, want -8000 from replacement", transport)
	}
}

func TestCrossMonthReportAfterModificationAndDeletion(t *testing.T) {
	database, ctx := openAcceptanceDB(t)
	svc := newLedgerService(t, database)
	fixture := seedLedgerFixture(t, database, ctx)
	location, _ := time.LoadLocation("Asia/Shanghai")
	transportID := addCategory(t, database, ctx, fixture.userID, "transport", "交通", "expense")
	taxiID := addCategory(t, database, ctx, fixture.userID, "taxi", "打车", "expense")
	salaryID := addCategory(t, database, ctx, fixture.userID, "salary", "工资", "income")

	januaryFood := postManualEntry(t, svc, ctx, fixture, "expense", "100.00", fixture.categoryID, time.Date(2026, 1, 10, 12, 0, 0, 0, location), "一月餐饮")
	februaryTaxi := postManualEntry(t, svc, ctx, fixture, "expense", "30.00", taxiID, time.Date(2026, 2, 5, 8, 0, 0, 0, location), "二月打车")
	postManualEntry(t, svc, ctx, fixture, "income", "5000.00", salaryID, time.Date(2026, 2, 25, 9, 0, 0, 0, location), "二月工资")

	moveAndModify, err := svc.RequestEntryCorrection(ctx, service.EntryCorrectionInput{
		UserID:          fixture.userID,
		ConversationID:  fixture.conversationID,
		EntryID:         januaryFood.ID,
		EntryType:       "expense",
		Amount:          "80.00",
		CategoryID:      transportID,
		PaymentMethodID: fixture.paymentMethodID,
		OccurredAt:      time.Date(2026, 2, 10, 10, 0, 0, 0, location),
		Note:            "更正到二月交通",
	})
	if err != nil {
		t.Fatalf("request cross-month correction: %v", err)
	}
	if _, err := svc.ConfirmAction(ctx, fixture.userID, moveAndModify.ID); err != nil {
		t.Fatalf("confirm cross-month correction: %v", err)
	}
	removeTaxi, err := svc.RequestEntryReversal(ctx, fixture.userID, fixture.conversationID, februaryTaxi.ID)
	if err != nil {
		t.Fatalf("request taxi deletion: %v", err)
	}
	if _, err := svc.ConfirmAction(ctx, fixture.userID, removeTaxi.ID); err != nil {
		t.Fatalf("confirm taxi deletion: %v", err)
	}

	january, err := svc.PeriodCategoryReport(ctx, fixture.userID, biztime.ThisMonth, time.Date(2026, 1, 31, 23, 0, 0, 0, location))
	if err != nil {
		t.Fatalf("January report: %v", err)
	}
	if january.IncomeMinor != 0 || january.ExpenseMinor != 0 || january.NetMinor != 0 {
		t.Fatalf("January totals = income %d expense %d net %d, want all zero", january.IncomeMinor, january.ExpenseMinor, january.NetMinor)
	}
	januaryFoodTotal := categoryTotals(january)["餐饮"]
	if januaryFoodTotal.AmountMinor != 0 || januaryFoodTotal.EntryCount != 2 {
		t.Fatalf("January 餐饮 = %+v, want -100 reversed to net zero", januaryFoodTotal)
	}

	february, err := svc.PeriodCategoryReport(ctx, fixture.userID, biztime.ThisMonth, time.Date(2026, 2, 28, 23, 0, 0, 0, location))
	if err != nil {
		t.Fatalf("February report: %v", err)
	}
	if february.IncomeMinor != 500000 || february.ExpenseMinor != 8000 || february.NetMinor != 492000 {
		t.Fatalf("February totals = income %d expense %d net %d, want 500000/8000/492000", february.IncomeMinor, february.ExpenseMinor, february.NetMinor)
	}
	byName := categoryTotals(february)
	if transport := byName["交通"]; transport.AmountMinor != -8000 || transport.EntryCount != 1 {
		t.Fatalf("February 交通 = %+v, want replacement -8000 only", transport)
	}
	if taxi := byName["打车"]; taxi.AmountMinor != 0 || taxi.EntryCount != 2 {
		t.Fatalf("February 打车 = %+v, want original plus reversal net zero", taxi)
	}
	if salary := byName["工资"]; salary.AmountMinor != 500000 || salary.EntryCount != 1 {
		t.Fatalf("February 工资 = %+v, want income +500000", salary)
	}

	februaryStart := time.Date(2026, 2, 1, 0, 0, 0, 0, location)
	marchStart := time.Date(2026, 3, 1, 0, 0, 0, 0, location)
	filtered, err := svc.ListEntries(ctx, domain.LedgerFilter{
		UserID:     fixture.userID,
		Start:      &februaryStart,
		End:        &marchStart,
		CategoryID: transportID,
		Limit:      20,
	})
	if err != nil {
		t.Fatalf("filtered ledger query: %v", err)
	}
	if len(filtered) != 1 || filtered[0].AmountMinor != -8000 || filtered[0].CategoryID != transportID {
		t.Fatalf("filtered February transport entries = %+v, want only -8000 replacement", filtered)
	}
}
