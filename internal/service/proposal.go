package service

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/money"
)

const (
	defaultExpenseCategoryCode = "other_expense"
	defaultIncomeCategoryCode  = "other_income"
	incomeNeutralPaymentCode   = "unspecified"
	maxProposalNoteRunes       = 500
	maxProposalDateTextRunes   = 100
)

// TransactionProposalNormalizer 将模型生成的交易参数归一化为完整草稿或明确追问。
// 它只执行确定性内存计算，不读写数据库。
type TransactionProposalNormalizer struct {
	clock *biztime.Clock
	now   func() time.Time
}

// NewTransactionProposalNormalizer 创建交易提议归一化器。
func NewTransactionProposalNormalizer(clock *biztime.Clock) (*TransactionProposalNormalizer, error) {
	if clock == nil {
		return nil, fmt.Errorf("创建交易提议归一化器失败：业务时钟不能为空")
	}
	return &TransactionProposalNormalizer{clock: clock, now: time.Now}, nil
}

// Normalize 使用归一化器当前时间执行归一化。
func (n *TransactionProposalNormalizer) Normalize(
	args domain.TransactionProposalArguments,
	metadata domain.LedgerMetadata,
	base *domain.NormalizedTransactionProposal,
) domain.TransactionProposalDecision {
	return n.NormalizeAt(args, metadata, base, n.now())
}

// NormalizeAt 使用指定参考时间归一化交易参数，并支持与已有未完成草稿合并。
// 新参数中的非空值会覆盖基础草稿，未提供的字段沿用基础草稿，再应用默认值。
func (n *TransactionProposalNormalizer) NormalizeAt(
	args domain.TransactionProposalArguments,
	metadata domain.LedgerMetadata,
	base *domain.NormalizedTransactionProposal,
	reference time.Time,
) domain.TransactionProposalDecision {
	decision := domain.TransactionProposalDecision{
		Draft: domain.NormalizedTransactionProposal{Currency: "CNY"},
	}
	if base != nil {
		decision.Draft = *base
	}
	decision.Draft.Currency = "CNY"
	if reference.IsZero() {
		reference = n.now()
	}

	decision.Draft.EntryType = n.normalizeEntryType(args.EntryType, decision.Draft.EntryType, &decision)
	n.normalizeCategory(args.CategoryCode, metadata, base != nil, &decision)
	n.normalizePaymentMethod(args.PaymentMethodCode, metadata, base != nil, &decision)
	n.normalizeOccurredAt(args.OccurredAt, args.DateText, args.TimeHint, reference, &decision)
	n.normalizeAmount(args.Amount, &decision)
	n.normalizeNote(args.Note, &decision)

	if len(decision.InvalidFields) > 0 {
		decision.Status = domain.ProposalInvalid
		return decision
	}
	if len(decision.MissingFields) > 0 {
		decision.Status = domain.ProposalNeedsClarification
		decision.Question = proposalQuestion(decision.MissingFields, decision.Draft.Note, decision.Draft.DateText)
		return decision
	}
	if _, err := decision.Draft.EntryDraft(); err != nil {
		decision.Status = domain.ProposalInvalid
		decision.InvalidFields = append(decision.InvalidFields, domain.ProposalFieldIssue{
			Field: "draft", Code: "invalid_draft", Message: "交易草稿字段不完整或不合法",
		})
		return decision
	}
	decision.Status = domain.ProposalPendingConfirmation
	decision.Summary = proposalSummary(decision.Draft, n.clock.Location())
	return decision
}

func (n *TransactionProposalNormalizer) normalizeEntryType(raw string, current domain.EntryType, decision *domain.TransactionProposalDecision) domain.EntryType {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		if current == "" {
			addDefaultApplied(decision, "entry_type")
			return domain.EntryExpense
		}
		if current != domain.EntryExpense && current != domain.EntryIncome {
			addInvalidField(decision, "entry_type", "invalid_entry_type", "entry_type 必须是 expense 或 income")
		}
		return current
	}
	switch domain.EntryType(raw) {
	case domain.EntryExpense, domain.EntryIncome:
		return domain.EntryType(raw)
	default:
		addInvalidField(decision, "entry_type", "invalid_entry_type", "entry_type 必须是 expense 或 income")
		return current
	}
}

func (n *TransactionProposalNormalizer) normalizeCategory(raw string, metadata domain.LedgerMetadata, hasBase bool, decision *domain.TransactionProposalDecision) {
	entryType := decision.Draft.EntryType
	if entryType != domain.EntryExpense && entryType != domain.EntryIncome {
		return
	}
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw != "" {
		option, ok := findCategoryOption(metadata.Categories, raw, entryType)
		if !ok {
			if categoryCodeExists(metadata.Categories, raw) {
				addInvalidField(decision, "category_code", "category_kind_mismatch", "分类与当前收支类型不匹配")
			} else {
				addInvalidField(decision, "category_code", "unknown_category", "指定的分类不存在")
			}
			return
		}
		setCategory(&decision.Draft, option)
		return
	}
	if hasBase && decision.Draft.CategoryCode != "" {
		if option, ok := findCategoryOption(metadata.Categories, decision.Draft.CategoryCode, entryType); ok {
			setCategory(&decision.Draft, option)
			return
		}
		clearCategory(&decision.Draft)
	}
	defaultCode := defaultExpenseCategoryCode
	if entryType == domain.EntryIncome {
		defaultCode = defaultIncomeCategoryCode
	}
	if option, ok := findCategoryOption(metadata.Categories, defaultCode, entryType); ok {
		setCategory(&decision.Draft, option)
		addDefaultApplied(decision, "category_code")
		return
	}
	addMissingField(decision, "category_code")
}

func (n *TransactionProposalNormalizer) normalizePaymentMethod(raw string, metadata domain.LedgerMetadata, hasBase bool, decision *domain.TransactionProposalDecision) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw != "" {
		option, ok := findPaymentOption(metadata.PaymentMethods, raw)
		if !ok {
			addInvalidField(decision, "payment_method_code", "unknown_payment_method", "指定的支付方式不存在")
			return
		}
		setPaymentMethod(&decision.Draft, option)
		return
	}
	if hasBase && decision.Draft.PaymentMethodCode != "" {
		if option, ok := findPaymentOption(metadata.PaymentMethods, decision.Draft.PaymentMethodCode); ok {
			setPaymentMethod(&decision.Draft, option)
			return
		}
		clearPaymentMethod(&decision.Draft)
	}
	// 收入未说明渠道时不继承消费默认方式，使用中性“未指定”。
	if decision.Draft.EntryType == domain.EntryIncome {
		if option, ok := findPaymentOption(metadata.PaymentMethods, incomeNeutralPaymentCode); ok {
			setPaymentMethod(&decision.Draft, option)
			addDefaultApplied(decision, "payment_method_code")
			return
		}
		addMissingField(decision, "payment_method_code")
		return
	}
	for _, option := range metadata.PaymentMethods {
		if option.Default {
			setPaymentMethod(&decision.Draft, option)
			addDefaultApplied(decision, "payment_method_code")
			return
		}
	}
	addMissingField(decision, "payment_method_code")
}

const (
	timeHintExact       = "exact"
	timeHintUnspecified = "unspecified"
	timeHintMorning     = "morning"
	timeHintNoon        = "noon"
	timeHintAfternoon   = "afternoon"
	timeHintEvening     = "evening"
	timeHintNight       = "night"
)

func (n *TransactionProposalNormalizer) normalizeOccurredAt(raw, dateText, rawHint string, reference time.Time, decision *domain.TransactionProposalDecision) {
	hint := strings.ToLower(strings.TrimSpace(rawHint))
	if !validTimeHint(hint) {
		addInvalidField(decision, "time_hint", "invalid_time_hint", "time_hint 必须是 exact、unspecified、morning、noon、afternoon、evening 或 night")
		return
	}
	raw = strings.TrimSpace(raw)
	if raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			addInvalidField(decision, "occurred_at", "invalid_occurred_at", "occurred_at 必须是带时区的 RFC3339 时间")
			return
		}
		if hint == "" {
			if decision.Draft.TimeHint != "" && decision.Draft.TimeHint != timeHintExact {
				hint = decision.Draft.TimeHint
			} else {
				local := parsed.In(n.clock.Location())
				if local.Hour() == 0 && local.Minute() == 0 && local.Second() == 0 && local.Nanosecond() == 0 {
					// 兼容旧模型把“只有日期”错误编码成当天零点的情况，统一按日期锚点中午处理。
					hint = timeHintUnspecified
				} else {
					hint = timeHintExact
				}
			}
		}
		decision.Draft.OccurredAt = applyTimeHint(parsed, hint, n.clock.Location())
		decision.Draft.TimeHint = hint
		decision.Draft.DateText = ""
		decision.Draft.DateNeedsClarification = false
		return
	}
	dateText = strings.TrimSpace(dateText)
	if utf8.RuneCountInString(dateText) > maxProposalDateTextRunes {
		addInvalidField(decision, "date_text", "date_text_too_long", "模糊日期表达不能超过 100 个字符")
		return
	}
	if dateText != "" {
		decision.Draft.OccurredAt = time.Time{}
		decision.Draft.DateText = dateText
		decision.Draft.DateNeedsClarification = true
		if hint == "" {
			hint = timeHintUnspecified
		}
		decision.Draft.TimeHint = hint
		addMissingField(decision, "occurred_at")
		return
	}
	if decision.Draft.DateNeedsClarification {
		addMissingField(decision, "occurred_at")
		return
	}
	if decision.Draft.OccurredAt.IsZero() {
		if hint != "" && hint != timeHintExact {
			// 没有日期但存在明确时段时，使用业务时区的当天日期并应用统一锚点。
			decision.Draft.OccurredAt = applyTimeHint(reference, hint, n.clock.Location())
			decision.Draft.TimeHint = hint
		} else {
			decision.Draft.OccurredAt = reference.In(n.clock.Location())
			decision.Draft.TimeHint = timeHintExact
		}
		decision.Draft.DateText = ""
		decision.Draft.DateNeedsClarification = false
		addDefaultApplied(decision, "occurred_at")
	}
}

func validTimeHint(hint string) bool {
	switch hint {
	case "", timeHintExact, timeHintUnspecified, timeHintMorning, timeHintNoon, timeHintAfternoon, timeHintEvening, timeHintNight:
		return true
	default:
		return false
	}
}

func applyTimeHint(parsed time.Time, hint string, location *time.Location) time.Time {
	if hint == timeHintExact {
		return parsed
	}
	hour := 12
	switch hint {
	case timeHintMorning:
		hour = 8
	case timeHintNoon:
		hour = 12
	case timeHintAfternoon:
		hour = 15
	case timeHintEvening:
		hour = 18
	case timeHintNight:
		hour = 21
	}
	local := parsed.In(location)
	return time.Date(local.Year(), local.Month(), local.Day(), hour, 0, 0, 0, location)
}

func (n *TransactionProposalNormalizer) normalizeAmount(raw string, decision *domain.TransactionProposalDecision) {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		minor, err := money.ParseAmount(raw)
		if err != nil {
			addInvalidField(decision, "amount", "invalid_amount", "金额必须是大于 0 且最多两位小数的十进制字符串")
			return
		}
		decision.Draft.AmountMinor = minor
		return
	}
	if decision.Draft.AmountMinor <= 0 {
		addMissingField(decision, "amount")
	}
}

func (n *TransactionProposalNormalizer) normalizeNote(raw string, decision *domain.TransactionProposalDecision) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if utf8.RuneCountInString(raw) > maxProposalNoteRunes {
		addInvalidField(decision, "note", "note_too_long", "备注不能超过 500 个字符")
		return
	}
	decision.Draft.Note = raw
}

func findCategoryOption(options []domain.NamedOption, code string, kind domain.EntryType) (domain.NamedOption, bool) {
	for _, option := range options {
		if option.Code == code && option.Kind == string(kind) {
			return option, true
		}
	}
	return domain.NamedOption{}, false
}

func categoryCodeExists(options []domain.NamedOption, code string) bool {
	for _, option := range options {
		if option.Code == code {
			return true
		}
	}
	return false
}

func findPaymentOption(options []domain.NamedOption, code string) (domain.NamedOption, bool) {
	for _, option := range options {
		if option.Code == code {
			return option, true
		}
	}
	return domain.NamedOption{}, false
}

func setCategory(draft *domain.NormalizedTransactionProposal, option domain.NamedOption) {
	draft.CategoryID = option.ID
	draft.CategoryCode = option.Code
	draft.CategoryName = option.Name
}

func clearCategory(draft *domain.NormalizedTransactionProposal) {
	draft.CategoryID = ""
	draft.CategoryCode = ""
	draft.CategoryName = ""
}

func setPaymentMethod(draft *domain.NormalizedTransactionProposal, option domain.NamedOption) {
	draft.PaymentMethodID = option.ID
	draft.PaymentMethodCode = option.Code
	draft.PaymentMethodName = option.Name
}

func clearPaymentMethod(draft *domain.NormalizedTransactionProposal) {
	draft.PaymentMethodID = ""
	draft.PaymentMethodCode = ""
	draft.PaymentMethodName = ""
}

func addMissingField(decision *domain.TransactionProposalDecision, field string) {
	for _, existing := range decision.MissingFields {
		if existing == field {
			return
		}
	}
	decision.MissingFields = append(decision.MissingFields, field)
}

func addInvalidField(decision *domain.TransactionProposalDecision, field, code, message string) {
	decision.InvalidFields = append(decision.InvalidFields, domain.ProposalFieldIssue{Field: field, Code: code, Message: message})
}

func addDefaultApplied(decision *domain.TransactionProposalDecision, field string) {
	for _, existing := range decision.DefaultsApplied {
		if existing == field {
			return
		}
	}
	decision.DefaultsApplied = append(decision.DefaultsApplied, field)
}

func proposalQuestion(missing []string, note, dateText string) string {
	questions := make([]string, 0, len(missing))
	for _, field := range missing {
		switch field {
		case "amount":
			if note != "" {
				questions = append(questions, fmt.Sprintf("请问这笔“%s”的金额是多少？", note))
			} else {
				questions = append(questions, "请问这笔交易的金额是多少？")
			}
		case "payment_method_code":
			questions = append(questions, "请问这笔交易使用的是哪种支付方式？")
		case "category_code":
			questions = append(questions, "请问这笔交易属于哪个分类？")
		case "occurred_at":
			if dateText != "" {
				questions = append(questions, fmt.Sprintf("请问“%s”具体是哪一天？", dateText))
			} else {
				questions = append(questions, "请问这笔交易具体是哪一天发生的？")
			}
		}
	}
	return strings.Join(questions, " ")
}

func proposalSummary(draft domain.NormalizedTransactionProposal, location *time.Location) string {
	typeName := "支出"
	if draft.EntryType == domain.EntryIncome {
		typeName = "收入"
	}
	summary := fmt.Sprintf("%s %s 元，%s，%s，%s",
		typeName,
		money.FormatAmount(draft.AmountMinor),
		draft.CategoryName,
		draft.PaymentMethodName,
		draft.OccurredAt.In(location).Format("2006-01-02 15:04"),
	)
	if draft.Note != "" {
		summary += "，备注：" + draft.Note
	}
	return summary
}
