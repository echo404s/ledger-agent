package domain

import "time"

// QuerySpendingArguments 是 query_spending 工具的参数契约。
type QuerySpendingArguments struct {
	Period       string `json:"period"`
	CategoryCode string `json:"category_code,omitempty"`
}

// SpendingCategoryTotal 表示某个支出分类在周期内的净支出。
type SpendingCategoryTotal struct {
	CategoryCode string `json:"category_code"`
	CategoryName string `json:"category_name"`
	AmountMinor  int64  `json:"amount_minor"`
	Amount       string `json:"amount"`
	EntryCount   int64  `json:"entry_count"`
}

// SpendingSummary 是 query_spending 返回给模型的确定性统计结果。
// 金额字段同时提供整数分与格式化字符串，避免模型自行做浮点换算。
type SpendingSummary struct {
	Period            string                  `json:"period"`
	Start             time.Time               `json:"start"`
	End               time.Time               `json:"end"`
	Currency          string                  `json:"currency"`
	CategoryCode      string                  `json:"category_code,omitempty"`
	TotalExpenseMinor int64                   `json:"total_expense_minor"`
	TotalExpense      string                  `json:"total_expense"`
	EntryCount        int64                   `json:"entry_count"`
	Categories        []SpendingCategoryTotal `json:"categories"`
}
