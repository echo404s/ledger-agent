package dao

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/echo404/ledger-agent/internal/domain"
)

// GetAction 返回当前用户拥有的动作；若 pending 已过期，会先原子标记为 expired。
func (p *Postgres) GetAction(ctx context.Context, userID, actionID string, now time.Time) (domain.PendingAction, error) {
	now = now.UTC()
	var result domain.PendingAction
	err := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := getActionForUpdate(tx, userID, actionID)
		if err != nil {
			return err
		}
		action := row.domain()
		if action.Status == domain.ActionPending && !now.Before(action.ExpiresAt) {
			if err := expireAction(tx, action.ID, action.UserID, now); err != nil {
				return err
			}
			action.Status = domain.ActionExpired
			action.DecidedAt = &now
			action.UpdatedAt = now
		}
		result = action
		return nil
	})
	return result, err
}

// GetPendingAction 返回会话中唯一有效的 pending 动作；不存在或已过期时返回 nil。
func (p *Postgres) GetPendingAction(ctx context.Context, userID, conversationID string, now time.Time) (*domain.PendingAction, error) {
	now = now.UTC()
	var result *domain.PendingAction
	err := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row pendingActionRow
		find := tx.Model(&pendingActionRow{}).
			Where("user_id = ? AND conversation_id = ? AND status = ?", userID, conversationID, domain.ActionPending).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Take(&row)
		if errors.Is(find.Error, gorm.ErrRecordNotFound) {
			return nil
		}
		if find.Error != nil {
			return fmt.Errorf("load pending action by conversation through GORM: %w", find.Error)
		}
		action := row.domain()
		if !now.Before(action.ExpiresAt) {
			if err := expireAction(tx, action.ID, action.UserID, now); err != nil {
				return err
			}
			return nil
		}
		result = &action
		return nil
	})
	return result, err
}
