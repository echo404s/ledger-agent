package service

import (
	"context"
	"fmt"
	"time"

	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/money"
)

var expenseCategoryCodes = map[string]struct{}{
	"food": {}, "transport": {}, "shopping": {}, "housing": {},
	"entertainment": {}, "medical": {}, "learning": {}, "other_expense": {},
}

// QuerySpending 返回指定业务周期的确定性净支出统计；分类过滤只允许支出分类。
func (s *LedgerService) QuerySpending(ctx context.Context, userID string, period biztime.Period, categoryCode string) (domain.SpendingSummary, error) {
	if categoryCode != "" {
		if _, ok := expenseCategoryCodes[categoryCode]; !ok {
			return domain.SpendingSummary{}, fmt.Errorf("%w：不支持的支出分类 code %q", domain.ErrInvalidInput, categoryCode)
		}
	}
	report, err := s.PeriodCategoryReport(ctx, userID, period, time.Time{})
	if err != nil {
		return domain.SpendingSummary{}, err
	}
	summary := domain.SpendingSummary{
		Period:       report.Period,
		Start:        report.Start,
		End:          report.End,
		Currency:     "CNY",
		CategoryCode: categoryCode,
		Categories:   []domain.SpendingCategoryTotal{},
	}
	for _, category := range report.Categories {
		if category.CategoryKind != domain.EntryExpense {
			continue
		}
		if categoryCode != "" && category.CategoryCode != categoryCode {
			continue
		}
		spentMinor := -category.AmountMinor
		summary.Categories = append(summary.Categories, domain.SpendingCategoryTotal{
			CategoryCode: category.CategoryCode,
			CategoryName: category.CategoryName,
			AmountMinor:  spentMinor,
			Amount:       money.FormatAmount(spentMinor),
			EntryCount:   category.EntryCount,
		})
		summary.TotalExpenseMinor += spentMinor
		summary.EntryCount += category.EntryCount
	}
	summary.TotalExpense = money.FormatAmount(summary.TotalExpenseMinor)
	return summary, nil
}
