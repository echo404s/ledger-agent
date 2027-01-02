package dao

import (
	"context"
	"fmt"
	"time"

	"github.com/echo404/ledger-agent/internal/domain"
)

// ListEntries queries immutable ledger rows using GORM's Model/Select/Where
// query builder.
func (p *Postgres) ListEntries(ctx context.Context, filter domain.LedgerFilter) ([]domain.LedgerEntry, error) {
	query := p.db.WithContext(ctx).
		Model(&ledgerEntryRow{}).
		Select(ledgerEntryColumns).
		Where("user_id = ?", filter.UserID)
	if filter.Start != nil {
		query = query.Where("occurred_at >= ?", filter.Start.UTC())
	}
	if filter.End != nil {
		query = query.Where("occurred_at < ?", filter.End.UTC())
	}
	if filter.CategoryID != "" {
		query = query.Where("category_id = ?", filter.CategoryID)
	}
	if filter.PaymentMethodID != "" {
		query = query.Where("payment_method_id = ?", filter.PaymentMethodID)
	}
	if len(filter.EntryTypes) > 0 {
		values := make([]string, len(filter.EntryTypes))
		for i, entryType := range filter.EntryTypes {
			values[i] = string(entryType)
		}
		query = query.Where("entry_type IN ?", values)
	}

	var rows []ledgerEntryRow
	if err := query.
		Order("occurred_at DESC, created_at DESC, id DESC").
		Limit(filter.Limit).
		Offset(filter.Offset).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list ledger entries through GORM: %w", err)
	}
	entries := make([]domain.LedgerEntry, len(rows))
	for i, row := range rows {
		entries[i] = row.domain()
	}
	return entries, nil
}

type categoryAggregateRow struct {
	CategoryID   string `gorm:"column:category_id"`
	CategoryCode string `gorm:"column:category_code"`
	CategoryName string `gorm:"column:category_name"`
	CategoryKind string `gorm:"column:category_kind"`
	AmountMinor  int64  `gorm:"column:amount_minor"`
	EntryCount   int64  `gorm:"column:entry_count"`
}

// AggregateByCategory sums signed entries in the half-open range [start, end),
// grouped by category. GORM joins the category metadata and scans aggregate
// columns into typed results; no Row SQL is used.
func (p *Postgres) AggregateByCategory(ctx context.Context, userID string, start, end time.Time) ([]domain.CategoryAggregate, error) {
	var rows []categoryAggregateRow
	if err := p.db.WithContext(ctx).
		Table("ledger_entries AS le").
		Select(`
			le.category_id::text AS category_id,
			c.code AS category_code,
			c.name AS category_name,
			c.kind AS category_kind,
			SUM(le.amount_minor)::bigint AS amount_minor,
			COUNT(*)::bigint AS entry_count`).
		Joins("JOIN categories AS c ON c.id = le.category_id AND c.user_id = le.user_id").
		Where("le.user_id = ? AND le.occurred_at >= ? AND le.occurred_at < ?", userID, start.UTC(), end.UTC()).
		Group("le.category_id, c.code, c.name, c.kind").
		Order("c.kind ASC, c.name ASC, le.category_id ASC").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("aggregate ledger entries through GORM: %w", err)
	}
	aggregates := make([]domain.CategoryAggregate, len(rows))
	for i, row := range rows {
		aggregates[i] = domain.CategoryAggregate{
			CategoryID:   row.CategoryID,
			CategoryCode: row.CategoryCode,
			CategoryName: row.CategoryName,
			CategoryKind: domain.EntryType(row.CategoryKind),
			AmountMinor:  row.AmountMinor,
			EntryCount:   row.EntryCount,
		}
	}
	return aggregates, nil
}
