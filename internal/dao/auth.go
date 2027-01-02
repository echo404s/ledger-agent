package dao

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/echo404/ledger-agent/internal/domain"
)

type userRow struct {
	ID           string    `gorm:"column:id;type:uuid;primaryKey"`
	Username     string    `gorm:"column:username"`
	PasswordHash string    `gorm:"column:password_hash"`
	CreatedAt    time.Time `gorm:"column:created_at"`
	UpdatedAt    time.Time `gorm:"column:updated_at"`
}

func (userRow) TableName() string { return "users" }

type sessionRow struct {
	ID         string     `gorm:"column:id;type:uuid;primaryKey"`
	UserID     string     `gorm:"column:user_id;type:uuid"`
	TokenHash  string     `gorm:"column:token_hash;type:char(64)"`
	ExpiresAt  time.Time  `gorm:"column:expires_at"`
	CreatedAt  time.Time  `gorm:"column:created_at"`
	LastSeenAt time.Time  `gorm:"column:last_seen_at"`
	RevokedAt  *time.Time `gorm:"column:revoked_at"`
}

func (sessionRow) TableName() string { return "user_sessions" }

type paymentMethodRow struct {
	ID        string `gorm:"column:id;type:uuid;primaryKey"`
	UserID    string `gorm:"column:user_id;type:uuid"`
	Code      string `gorm:"column:code"`
	Name      string `gorm:"column:name"`
	IsDefault bool   `gorm:"column:is_default"`
}

func (paymentMethodRow) TableName() string { return "payment_methods" }

type categoryRow struct {
	ID        string `gorm:"column:id;type:uuid;primaryKey"`
	UserID    string `gorm:"column:user_id;type:uuid"`
	Code      string `gorm:"column:code"`
	Name      string `gorm:"column:name"`
	Kind      string `gorm:"column:kind"`
	SortOrder int    `gorm:"column:sort_order"`
	IsActive  bool   `gorm:"column:is_active"`
}

func (categoryRow) TableName() string { return "categories" }

type conversationRow struct {
	ID     string `gorm:"column:id;type:uuid;primaryKey"`
	UserID string `gorm:"column:user_id;type:uuid"`
	Title  string `gorm:"column:title"`
}

func (conversationRow) TableName() string { return "conversations" }

// CreateUserWithDefaults provisions a single user plus the payment methods,
// categories and manual-entry conversation needed by the mobile page.
func (p *Postgres) CreateUserWithDefaults(ctx context.Context, username, passwordHash string) (domain.User, error) {
	user := domain.User{ID: uuid.NewString(), Username: username}
	err := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&userRow{ID: user.ID, Username: username, PasswordHash: passwordHash}).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return domain.ErrUsernameTaken
			}
			return fmt.Errorf("create user through GORM: %w", err)
		}
		payments := []paymentMethodRow{
			{ID: uuid.NewString(), UserID: user.ID, Code: "wechat", Name: "微信", IsDefault: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "alipay", Name: "支付宝"},
			{ID: uuid.NewString(), UserID: user.ID, Code: "bank_card", Name: "银行卡"},
			{ID: uuid.NewString(), UserID: user.ID, Code: "cash", Name: "现金"},
			{ID: uuid.NewString(), UserID: user.ID, Code: "unspecified", Name: "未指定"},
		}
		if err := tx.Create(&payments).Error; err != nil {
			return fmt.Errorf("create payment methods through GORM: %w", err)
		}
		categories := []categoryRow{
			{ID: uuid.NewString(), UserID: user.ID, Code: "food", Name: "餐饮", Kind: "expense", SortOrder: 1, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "transport", Name: "交通", Kind: "expense", SortOrder: 2, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "shopping", Name: "购物", Kind: "expense", SortOrder: 3, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "housing", Name: "居住", Kind: "expense", SortOrder: 4, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "entertainment", Name: "娱乐", Kind: "expense", SortOrder: 5, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "medical", Name: "医疗", Kind: "expense", SortOrder: 6, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "learning", Name: "学习", Kind: "expense", SortOrder: 7, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "other_expense", Name: "其他支出", Kind: "expense", SortOrder: 99, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "salary", Name: "工资", Kind: "income", SortOrder: 1, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "bonus", Name: "奖金", Kind: "income", SortOrder: 2, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "investment", Name: "理财收益", Kind: "income", SortOrder: 3, IsActive: true},
			{ID: uuid.NewString(), UserID: user.ID, Code: "other_income", Name: "其他收入", Kind: "income", SortOrder: 99, IsActive: true},
		}
		if err := tx.Create(&categories).Error; err != nil {
			return fmt.Errorf("create categories through GORM: %w", err)
		}
		if err := tx.Create(&conversationRow{ID: uuid.NewString(), UserID: user.ID, Title: "手动记账"}).Error; err != nil {
			return fmt.Errorf("create default conversation through GORM: %w", err)
		}
		return nil
	})
	if err != nil {
		return domain.User{}, err
	}
	return user, nil
}

// FindUserForLogin returns the public user and encoded password hash.
func (p *Postgres) FindUserForLogin(ctx context.Context, username string) (domain.User, string, error) {
	var row userRow
	result := p.db.WithContext(ctx).Model(&userRow{}).Where("username = ?", username).Take(&row)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return domain.User{}, "", domain.ErrInvalidCredentials
	}
	if result.Error != nil {
		return domain.User{}, "", fmt.Errorf("find user through GORM: %w", result.Error)
	}
	return domain.User{ID: row.ID, Username: row.Username}, row.PasswordHash, nil
}

// CreateSession persists only the hash of an opaque session token.
func (p *Postgres) CreateSession(ctx context.Context, userID, tokenHash string, expiresAt, now time.Time) error {
	row := sessionRow{
		ID:         uuid.NewString(),
		UserID:     userID,
		TokenHash:  tokenHash,
		ExpiresAt:  expiresAt,
		CreatedAt:  now,
		LastSeenAt: now,
	}
	if err := p.db.WithContext(ctx).Create(&row).Error; err != nil {
		return fmt.Errorf("create session through GORM: %w", err)
	}
	return nil
}

// FindSessionUser validates a non-revoked, non-expired session token hash.
func (p *Postgres) FindSessionUser(ctx context.Context, tokenHash string, now time.Time) (domain.User, error) {
	var session sessionRow
	result := p.db.WithContext(ctx).Model(&sessionRow{}).
		Where("token_hash = ? AND revoked_at IS NULL AND expires_at > ?", tokenHash, now).
		Take(&session)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return domain.User{}, domain.ErrUnauthenticated
	}
	if result.Error != nil {
		return domain.User{}, fmt.Errorf("find session through GORM: %w", result.Error)
	}
	var user userRow
	result = p.db.WithContext(ctx).Model(&userRow{}).Where("id = ?", session.UserID).Take(&user)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return domain.User{}, domain.ErrUnauthenticated
	}
	if result.Error != nil {
		return domain.User{}, fmt.Errorf("find session user through GORM: %w", result.Error)
	}
	return domain.User{ID: user.ID, Username: user.Username}, nil
}

// RevokeSession marks a session revoked; unknown or already revoked tokens are
// treated as successful logout.
func (p *Postgres) RevokeSession(ctx context.Context, tokenHash string, now time.Time) error {
	if err := p.db.WithContext(ctx).Model(&sessionRow{}).
		Where("token_hash = ? AND revoked_at IS NULL", tokenHash).
		Update("revoked_at", now).Error; err != nil {
		return fmt.Errorf("revoke session through GORM: %w", err)
	}
	return nil
}

// LedgerMetadata returns the authenticated user's manual-entry options.
func (p *Postgres) LedgerMetadata(ctx context.Context, userID string) (domain.LedgerMetadata, error) {
	var user userRow
	if err := p.db.WithContext(ctx).Model(&userRow{}).Where("id = ?", userID).Take(&user).Error; err != nil {
		return domain.LedgerMetadata{}, fmt.Errorf("load user metadata: %w", err)
	}
	var paymentRows []paymentMethodRow
	if err := p.db.WithContext(ctx).Model(&paymentMethodRow{}).
		Where("user_id = ?", userID).Order("is_default DESC, name ASC").Find(&paymentRows).Error; err != nil {
		return domain.LedgerMetadata{}, fmt.Errorf("load payment methods: %w", err)
	}
	var categoryRows []categoryRow
	if err := p.db.WithContext(ctx).Model(&categoryRow{}).
		Where("user_id = ? AND is_active = ?", userID, true).Order("kind ASC, sort_order ASC, name ASC").Find(&categoryRows).Error; err != nil {
		return domain.LedgerMetadata{}, fmt.Errorf("load categories: %w", err)
	}
	var conversation conversationRow
	if err := p.db.WithContext(ctx).Model(&conversationRow{}).
		Where("user_id = ?", userID).Order("created_at ASC").Take(&conversation).Error; err != nil {
		return domain.LedgerMetadata{}, fmt.Errorf("load default conversation: %w", err)
	}
	metadata := domain.LedgerMetadata{
		User:           domain.User{ID: user.ID, Username: user.Username},
		ConversationID: conversation.ID,
	}
	for _, row := range paymentRows {
		metadata.PaymentMethods = append(metadata.PaymentMethods, domain.NamedOption{ID: row.ID, Code: row.Code, Name: row.Name, Default: row.IsDefault})
	}
	for _, row := range categoryRows {
		metadata.Categories = append(metadata.Categories, domain.NamedOption{ID: row.ID, Code: row.Code, Name: row.Name, Kind: row.Kind})
	}
	return metadata, nil
}
