package dao

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/echo404/ledger-agent/internal/domain"
)

const (
	roleUser      = "user"
	roleAssistant = "assistant"
	roleTool      = "tool"
)

type messageRow struct {
	ID              string    `gorm:"column:id;type:uuid;primaryKey"`
	ConversationID  string    `gorm:"column:conversation_id;type:uuid"`
	ClientMessageID *string   `gorm:"column:client_message_id;type:uuid"`
	Role            string    `gorm:"column:role"`
	Content         string    `gorm:"column:content"`
	ToolCalls       []byte    `gorm:"column:tool_calls;type:jsonb"`
	ToolCallID      string    `gorm:"column:tool_call_id"`
	Sequence        int64     `gorm:"column:sequence;autoIncrement"`
	CreatedAt       time.Time `gorm:"column:created_at;autoCreateTime:false"`
}

func (messageRow) TableName() string { return "messages" }

type conversationDraftRow struct {
	ID             string            `gorm:"column:id;type:uuid;primaryKey"`
	UserID         string            `gorm:"column:user_id;type:uuid"`
	ConversationID string            `gorm:"column:conversation_id;type:uuid"`
	Kind           string            `gorm:"column:kind"`
	Payload        []byte            `gorm:"column:payload;type:jsonb"`
	MissingFields  postgresTextArray `gorm:"column:missing_fields;type:text[]"`
	Status         string            `gorm:"column:status"`
	ExpiresAt      time.Time         `gorm:"column:expires_at"`
	CreatedAt      time.Time         `gorm:"column:created_at;autoCreateTime:false"`
	UpdatedAt      time.Time         `gorm:"column:updated_at;autoCreateTime:false;autoUpdateTime:false"`
}

func (conversationDraftRow) TableName() string { return "conversation_drafts" }

// postgresTextArray 为 GORM 提供 PostgreSQL TEXT[] 的驱动编码与扫描。
type postgresTextArray []string

func (a postgresTextArray) Value() (driver.Value, error) {
	if len(a) == 0 {
		return "{}", nil
	}
	elements := make([]string, len(a))
	for index, value := range a {
		escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value)
		elements[index] = `"` + escaped + `"`
	}
	return "{" + strings.Join(elements, ",") + "}", nil
}

func (a *postgresTextArray) Scan(source any) error {
	if a == nil {
		return fmt.Errorf("不能向空的 PostgreSQL 文本数组指针写入值")
	}
	var text string
	switch value := source.(type) {
	case nil:
		*a = postgresTextArray{}
		return nil
	case string:
		text = value
	case []byte:
		text = string(value)
	default:
		return fmt.Errorf("不支持的 PostgreSQL 文本数组类型 %T", source)
	}
	values, err := parsePostgresTextArray(text)
	if err != nil {
		return err
	}
	*a = postgresTextArray(values)
	return nil
}

func parsePostgresTextArray(input string) ([]string, error) {
	text := strings.TrimSpace(input)
	if len(text) < 2 || text[0] != '{' || text[len(text)-1] != '}' {
		return nil, fmt.Errorf("无效的 PostgreSQL 文本数组：%q", input)
	}
	inner := text[1 : len(text)-1]
	if inner == "" {
		return []string{}, nil
	}
	values := make([]string, 0)
	for index := 0; index < len(inner); {
		var value strings.Builder
		if inner[index] == '"' {
			index++
			closed := false
			for index < len(inner) {
				if inner[index] == '\\' {
					index++
					if index >= len(inner) {
						return nil, fmt.Errorf("PostgreSQL 文本数组转义不完整")
					}
					value.WriteByte(inner[index])
					index++
					continue
				}
				if inner[index] == '"' {
					index++
					closed = true
					break
				}
				value.WriteByte(inner[index])
				index++
			}
			if !closed {
				return nil, fmt.Errorf("PostgreSQL 文本数组缺少结束引号")
			}
		} else {
			for index < len(inner) && inner[index] != ',' {
				if inner[index] == '\\' {
					index++
					if index >= len(inner) {
						return nil, fmt.Errorf("PostgreSQL 文本数组转义不完整")
					}
				}
				value.WriteByte(inner[index])
				index++
			}
		}
		values = append(values, value.String())
		if index == len(inner) {
			break
		}
		if inner[index] != ',' {
			return nil, fmt.Errorf("PostgreSQL 文本数组元素之间缺少逗号")
		}
		index++
		if index == len(inner) {
			return nil, fmt.Errorf("PostgreSQL 文本数组末尾缺少元素")
		}
	}
	return values, nil
}

// AppendConversationMessage 幂等追加一条会话消息。
// 用户消息携带 client_message_id 时，重复提交返回已有消息；其他角色该字段必须为空。
func (p *Postgres) AppendConversationMessage(ctx context.Context, userID string, message domain.ConversationMessage) (domain.ConversationMessage, error) {
	if err := validateConversationMessage(message); err != nil {
		return domain.ConversationMessage{}, err
	}
	toolCalls, err := json.Marshal(message.ToolCalls)
	if err != nil {
		return domain.ConversationMessage{}, fmt.Errorf("编码工具调用上下文失败：%w", err)
	}
	if len(message.ToolCalls) == 0 {
		toolCalls = []byte("[]")
	}
	row := messageRow{
		ID:             uuid.NewString(),
		ConversationID: message.ConversationID,
		Role:           message.Role,
		Content:        message.Content,
		ToolCalls:      toolCalls,
		ToolCallID:     message.ToolCallID,
		CreatedAt:      message.CreatedAt.UTC(),
	}
	if message.ClientMessageID != "" {
		clientID := message.ClientMessageID
		row.ClientMessageID = &clientID
	}
	if message.CreatedAt.IsZero() {
		row.CreatedAt = time.Now().UTC()
	}
	var saved domain.ConversationMessage
	err = p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockConversationOwned(tx, userID, message.ConversationID); err != nil {
			return err
		}
		if message.ClientMessageID != "" {
			existing, found, err := findMessageByClientID(tx, message.ConversationID, message.ClientMessageID)
			if err != nil {
				return err
			}
			if found {
				saved = existing
				return nil
			}
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		converted, err := conversationMessageFromRow(row)
		if err != nil {
			return err
		}
		saved = converted
		return nil
	})
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) && message.ClientMessageID != "" {
			existing, found, findErr := findMessageByClientID(p.db.WithContext(ctx), message.ConversationID, message.ClientMessageID)
			if findErr != nil {
				return domain.ConversationMessage{}, findErr
			}
			if found {
				return existing, nil
			}
		}
		return domain.ConversationMessage{}, fmt.Errorf("保存会话消息失败：%w", err)
	}
	return saved, nil
}

func validateConversationMessage(message domain.ConversationMessage) error {
	if strings.TrimSpace(message.ConversationID) == "" {
		return fmt.Errorf("%w：conversation_id 不能为空", domain.ErrInvalidInput)
	}
	if message.CreatedAt.IsZero() {
		message.CreatedAt = time.Now().UTC()
	}
	switch message.Role {
	case roleUser:
		if len(message.ToolCalls) != 0 || message.ToolCallID != "" {
			return fmt.Errorf("%w：user 消息不能携带工具调用上下文", domain.ErrInvalidInput)
		}
	case roleAssistant:
		if message.ClientMessageID != "" || message.ToolCallID != "" {
			return fmt.Errorf("%w：assistant 消息不能携带客户端消息 ID 或 tool_call_id", domain.ErrInvalidInput)
		}
		seen := make(map[string]struct{}, len(message.ToolCalls))
		for _, call := range message.ToolCalls {
			if strings.TrimSpace(call.ID) == "" || strings.TrimSpace(call.Name) == "" {
				return fmt.Errorf("%w：assistant 工具调用缺少 id 或 name", domain.ErrInvalidInput)
			}
			if _, exists := seen[call.ID]; exists {
				return fmt.Errorf("%w：assistant 工具调用 id 重复", domain.ErrInvalidInput)
			}
			seen[call.ID] = struct{}{}
			trimmed := bytes.TrimSpace(call.Arguments)
			if len(trimmed) == 0 || !json.Valid(trimmed) || trimmed[0] != '{' {
				return fmt.Errorf("%w：assistant 工具调用 arguments 必须是合法 JSON 对象", domain.ErrInvalidInput)
			}
		}
	case roleTool:
		if message.ClientMessageID != "" || strings.TrimSpace(message.ToolCallID) == "" || len(message.ToolCalls) != 0 {
			return fmt.Errorf("%w：tool 消息必须且只能携带非空 tool_call_id", domain.ErrInvalidInput)
		}
	default:
		return fmt.Errorf("%w：不支持的消息角色 %q", domain.ErrInvalidInput, message.Role)
	}
	if strings.TrimSpace(message.ClientMessageID) != "" && message.Role != roleUser {
		return fmt.Errorf("%w：只有 user 消息可以携带 client_message_id", domain.ErrInvalidInput)
	}
	return nil
}

func findMessageByClientID(db *gorm.DB, conversationID, clientMessageID string) (domain.ConversationMessage, bool, error) {
	var row messageRow
	result := db.Model(&messageRow{}).
		Where("conversation_id = ? AND client_message_id = ?", conversationID, clientMessageID).
		Take(&row)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return domain.ConversationMessage{}, false, nil
	}
	if result.Error != nil {
		return domain.ConversationMessage{}, false, fmt.Errorf("查询幂等会话消息失败：%w", result.Error)
	}
	message, err := conversationMessageFromRow(row)
	return message, err == nil, err
}

// ListRecentConversationMessages 返回最近 limit 条按时间升序排列的完整上下文消息。
// 返回窗口会移除开头不完整的工具调用组，避免出现只有 Tool 结果却没有对应 Assistant Tool Call。
func (p *Postgres) ListRecentConversationMessages(ctx context.Context, userID, conversationID string, limit int) ([]domain.ConversationMessage, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w：上下文消息条数必须在 1 到 200 之间", domain.ErrInvalidInput)
	}
	var messages []domain.ConversationMessage
	err := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockConversationOwned(tx, userID, conversationID); err != nil {
			return err
		}
		var rows []messageRow
		if err := tx.Model(&messageRow{}).
			Where("conversation_id = ?", conversationID).
			Order("sequence DESC").
			Limit(limit).
			Find(&rows).Error; err != nil {
			return fmt.Errorf("读取最近会话消息失败：%w", err)
		}
		messages = make([]domain.ConversationMessage, len(rows))
		for index := range rows {
			row := rows[len(rows)-1-index]
			message, err := conversationMessageFromRow(row)
			if err != nil {
				return err
			}
			messages[index] = message
		}
		messages = trimIncompleteLeadingToolGroups(messages)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return messages, nil
}

func trimIncompleteLeadingToolGroups(messages []domain.ConversationMessage) []domain.ConversationMessage {
	for len(messages) > 0 {
		if messages[0].Role == roleTool {
			index := 0
			for index < len(messages) && messages[index].Role == roleTool {
				index++
			}
			messages = messages[index:]
			continue
		}
		if messages[0].Role == roleAssistant && len(messages[0].ToolCalls) > 0 {
			expected := make(map[string]struct{}, len(messages[0].ToolCalls))
			for _, call := range messages[0].ToolCalls {
				expected[call.ID] = struct{}{}
			}
			index := 1
			for index < len(messages) && messages[index].Role == roleTool {
				delete(expected, messages[index].ToolCallID)
				index++
			}
			if len(expected) == 0 {
				break
			}
			messages = messages[index:]
			continue
		}
		break
	}
	return messages
}

func conversationMessageFromRow(row messageRow) (domain.ConversationMessage, error) {
	var toolCalls []domain.ConversationToolCall
	if len(row.ToolCalls) > 0 {
		if err := json.Unmarshal(row.ToolCalls, &toolCalls); err != nil {
			return domain.ConversationMessage{}, fmt.Errorf("解析消息工具调用失败：%w", err)
		}
	}
	clientID := ""
	if row.ClientMessageID != nil {
		clientID = *row.ClientMessageID
	}
	return domain.ConversationMessage{
		ID:              row.ID,
		ConversationID:  row.ConversationID,
		ClientMessageID: clientID,
		Role:            row.Role,
		Content:         row.Content,
		ToolCalls:       toolCalls,
		ToolCallID:      row.ToolCallID,
		Sequence:        row.Sequence,
		CreatedAt:       row.CreatedAt,
	}, nil
}

// lockConversationOwned 在事务内锁定会话并校验当前用户归属。
// 移除数据库外键后，写消息和草稿前依靠该行锁防止会话在写入期间被删除。
func lockConversationOwned(tx *gorm.DB, userID, conversationID string) error {
	var row conversationRow
	err := tx.Model(&conversationRow{}).
		Select("id", "user_id").
		Where("id = ? AND user_id = ?", conversationID, userID).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.ErrConversationNotFound
	}
	if err != nil {
		return fmt.Errorf("锁定并校验会话归属失败：%w", err)
	}
	return nil
}

// GetActiveDraft 返回当前会话正在收集信息的草稿；不存在或刚过期时返回 nil。
func (p *Postgres) GetActiveDraft(ctx context.Context, userID, conversationID string, now time.Time) (*domain.ConversationDraft, error) {
	now = now.UTC()
	var result *domain.ConversationDraft
	err := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockConversationOwned(tx, userID, conversationID); err != nil {
			return err
		}
		var row conversationDraftRow
		err := tx.Model(&conversationDraftRow{}).
			Where("user_id = ? AND conversation_id = ? AND status = ?", userID, conversationID, domain.ConversationDraftCollecting).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取澄清草稿失败：%w", err)
		}
		if !now.Before(row.ExpiresAt) {
			return expireDraftRow(tx, row.ID, userID, now)
		}
		draft, err := conversationDraftFromRow(row)
		if err != nil {
			return err
		}
		result = &draft
		return nil
	})
	return result, err
}

// SaveCollectingDraft 新建或更新当前会话唯一的 collecting 草稿。
func (p *Postgres) SaveCollectingDraft(ctx context.Context, draft domain.ConversationDraft, now time.Time) (domain.ConversationDraft, error) {
	now = now.UTC()
	if draft.UserID == "" || draft.ConversationID == "" {
		return domain.ConversationDraft{}, fmt.Errorf("%w：草稿必须包含 user_id 和 conversation_id", domain.ErrInvalidInput)
	}
	if draft.Kind == "" {
		draft.Kind = domain.ConversationDraftKindTransaction
	}
	if draft.Kind != domain.ConversationDraftKindTransaction {
		return domain.ConversationDraft{}, fmt.Errorf("%w：不支持的草稿类型 %q", domain.ErrInvalidInput, draft.Kind)
	}
	if !draft.ExpiresAt.After(now) {
		return domain.ConversationDraft{}, fmt.Errorf("%w：草稿过期时间必须晚于当前时间", domain.ErrInvalidInput)
	}
	payload, err := json.Marshal(draft.Payload)
	if err != nil {
		return domain.ConversationDraft{}, fmt.Errorf("编码澄清草稿失败：%w", err)
	}
	if draft.MissingFields == nil {
		draft.MissingFields = []string{}
	}
	var saved domain.ConversationDraft
	err = p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockConversationOwned(tx, draft.UserID, draft.ConversationID); err != nil {
			return err
		}
		var pendingCount int64
		if err := tx.Model(&pendingActionRow{}).
			Where("user_id = ? AND conversation_id = ? AND status = ?", draft.UserID, draft.ConversationID, domain.ActionPending).
			Count(&pendingCount).Error; err != nil {
			return fmt.Errorf("检查待确认动作失败：%w", err)
		}
		if pendingCount > 0 {
			return domain.ErrActionAlreadyPending
		}

		var existing conversationDraftRow
		err := tx.Model(&conversationDraftRow{}).
			Where("user_id = ? AND conversation_id = ? AND status = ?", draft.UserID, draft.ConversationID, domain.ConversationDraftCollecting).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Take(&existing).Error
		switch {
		case err == nil:
			if !now.Before(existing.ExpiresAt) {
				if err := expireDraftRow(tx, existing.ID, draft.UserID, now); err != nil {
					return err
				}
				existing = conversationDraftRow{}
			}
		case errors.Is(err, gorm.ErrRecordNotFound):
			existing = conversationDraftRow{}
		default:
			return fmt.Errorf("读取现有澄清草稿失败：%w", err)
		}

		if existing.ID != "" {
			update := tx.Model(&conversationDraftRow{}).
				Where("id = ? AND user_id = ? AND status = ?", existing.ID, draft.UserID, domain.ConversationDraftCollecting).
				Updates(map[string]any{
					"payload":        payload,
					"missing_fields": postgresTextArray(draft.MissingFields),
					"expires_at":     draft.ExpiresAt.UTC(),
					"updated_at":     now,
				})
			if update.Error != nil {
				return fmt.Errorf("更新澄清草稿失败：%w", update.Error)
			}
			if update.RowsAffected != 1 {
				return domain.ErrConversationDraftNotFound
			}
			row := conversationDraftRow{
				ID: existing.ID, UserID: draft.UserID, ConversationID: draft.ConversationID,
				Kind: existing.Kind, Payload: payload, MissingFields: postgresTextArray(draft.MissingFields),
				Status: string(domain.ConversationDraftCollecting), ExpiresAt: draft.ExpiresAt.UTC(),
				CreatedAt: existing.CreatedAt, UpdatedAt: now,
			}
			saved, err = conversationDraftFromRow(row)
			return err
		}

		row := conversationDraftRow{
			ID: uuid.NewString(), UserID: draft.UserID, ConversationID: draft.ConversationID,
			Kind: draft.Kind, Payload: payload, MissingFields: postgresTextArray(draft.MissingFields),
			Status: string(domain.ConversationDraftCollecting), ExpiresAt: draft.ExpiresAt.UTC(),
			CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("创建澄清草稿失败：%w", err)
		}
		saved, err = conversationDraftFromRow(row)
		return err
	})
	return saved, err
}

// CancelActiveDraft 将当前 collecting 草稿标记为 cancelled。没有活动草稿时返回 false。
func (p *Postgres) CancelActiveDraft(ctx context.Context, userID, conversationID string, now time.Time) (bool, error) {
	now = now.UTC()
	cancelled := false
	err := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockConversationOwned(tx, userID, conversationID); err != nil {
			return err
		}
		update := tx.Model(&conversationDraftRow{}).
			Where("user_id = ? AND conversation_id = ? AND status = ?", userID, conversationID, domain.ConversationDraftCollecting).
			Updates(map[string]any{"status": domain.ConversationDraftCancelled, "updated_at": now})
		if update.Error != nil {
			return fmt.Errorf("取消失败：%w", update.Error)
		}
		cancelled = update.RowsAffected == 1
		return nil
	})
	return cancelled, err
}

// CompleteCollectingDraftAndCreatePendingAction 在一个事务内完成草稿并创建待确认动作。
// 任一写入失败时草稿状态和待确认动作一起回滚。
func (p *Postgres) CompleteCollectingDraftAndCreatePendingAction(ctx context.Context, userID, conversationID string, proposal domain.NormalizedTransactionProposal, now, actionExpiresAt time.Time) (domain.PendingAction, error) {
	now = now.UTC()
	entryDraft, err := proposal.EntryDraft()
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("%w：%v", domain.ErrInvalidInput, err)
	}
	if !actionExpiresAt.After(now) {
		return domain.PendingAction{}, fmt.Errorf("%w：待确认动作过期时间必须晚于当前时间", domain.ErrInvalidInput)
	}
	proposalPayload, err := json.Marshal(proposal)
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("编码已完成草稿失败：%w", err)
	}
	entryPayload, err := json.Marshal(entryDraft)
	if err != nil {
		return domain.PendingAction{}, fmt.Errorf("编码待确认动作失败：%w", err)
	}
	var action domain.PendingAction
	expired := false
	err = p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockConversationOwned(tx, userID, conversationID); err != nil {
			return err
		}
		var draftRow conversationDraftRow
		err := tx.Model(&conversationDraftRow{}).
			Where("user_id = ? AND conversation_id = ? AND status = ?", userID, conversationID, domain.ConversationDraftCollecting).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Take(&draftRow).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrConversationDraftNotFound
		}
		if err != nil {
			return fmt.Errorf("读取待完成草稿失败：%w", err)
		}
		if !now.Before(draftRow.ExpiresAt) {
			if err := expireDraftRow(tx, draftRow.ID, userID, now); err != nil {
				return err
			}
			expired = true
			return nil
		}

		pending := pendingActionRow{
			ID: uuid.NewString(), UserID: userID, ConversationID: conversationID,
			Kind: domain.ActionKindCreateEntry, Payload: entryPayload,
			Status: string(domain.ActionPending), ExpiresAt: actionExpiresAt.UTC(),
			CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&pending).Error; err != nil {
			return mapCreateActionError(err)
		}
		update := tx.Model(&conversationDraftRow{}).
			Where("id = ? AND user_id = ? AND status = ?", draftRow.ID, userID, domain.ConversationDraftCollecting).
			Updates(map[string]any{
				"payload":        proposalPayload,
				"missing_fields": postgresTextArray{},
				"status":         domain.ConversationDraftCompleted,
				"updated_at":     now,
			})
		if update.Error != nil {
			return fmt.Errorf("标记澄清草稿完成失败：%w", update.Error)
		}
		if update.RowsAffected != 1 {
			return domain.ErrConversationDraftNotFound
		}
		action = pending.domain()
		return nil
	})
	if err != nil {
		return domain.PendingAction{}, err
	}
	if expired {
		return domain.PendingAction{}, domain.ErrConversationDraftExpired
	}
	return action, nil
}

func expireDraftRow(tx *gorm.DB, draftID, userID string, now time.Time) error {
	update := tx.Model(&conversationDraftRow{}).
		Where("id = ? AND user_id = ? AND status = ?", draftID, userID, domain.ConversationDraftCollecting).
		Updates(map[string]any{"status": domain.ConversationDraftExpired, "updated_at": now})
	if update.Error != nil {
		return fmt.Errorf("标记澄清草稿过期失败：%w", update.Error)
	}
	return nil
}

func conversationDraftFromRow(row conversationDraftRow) (domain.ConversationDraft, error) {
	var payload domain.NormalizedTransactionProposal
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		return domain.ConversationDraft{}, fmt.Errorf("解析澄清草稿内容失败：%w", err)
	}
	missing := append([]string(nil), []string(row.MissingFields)...)
	if missing == nil {
		missing = []string{}
	}
	return domain.ConversationDraft{
		ID: row.ID, UserID: row.UserID, ConversationID: row.ConversationID,
		Kind: row.Kind, Payload: payload, MissingFields: missing,
		Status: domain.ConversationDraftStatus(row.Status), ExpiresAt: row.ExpiresAt,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}
