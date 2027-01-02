package agent

import (
	"context"
	"encoding/json"
	"fmt"
)

// ToolNameQuerySpending 是查询确定性支出统计的只读工具名称。
const ToolNameQuerySpending = "query_spending"

var querySpendingSchema = json.RawMessage(`{
	"type":"object",
	"properties":{
		"period":{
			"type":"string",
			"enum":["today","yesterday","this_week","last_week","this_month","last_month"],
			"description":"统计周期：今天、昨天、本周、上周、本月、上月；按用户业务时区和自然周/自然月计算。"
		},
		"category_code":{
			"type":"string",
			"enum":["food","transport","shopping","housing","entertainment","medical","learning","other_expense"],
			"description":"可选支出分类 code；用户未指定分类时省略，返回全部支出分类汇总。"
		}
	},
	"required":["period"],
	"additionalProperties":false
}`)

// QuerySpendingTool 描述 query_spending 的模型参数契约；实际执行必须由 AgentService 注入当前用户后调用确定性统计服务。
type QuerySpendingTool struct{}

// NewQuerySpendingTool 创建支出统计工具描述。
func NewQuerySpendingTool() *QuerySpendingTool { return &QuerySpendingTool{} }

// Name 返回工具名称。
func (*QuerySpendingTool) Name() string { return ToolNameQuerySpending }

// Description 返回工具用途和统计口径说明。
func (*QuerySpendingTool) Description() string {
	return "查询当前用户指定自然周期的确定性支出统计，可按一个支出分类过滤。用户询问花了多少、餐饮/交通等分类支出、本月/上周消费时必须调用本工具，不能根据对话记忆猜测金额。工具已按退款、冲正和替换流水计算净支出。"
}

// Parameters 返回参数 JSON Schema。
func (*QuerySpendingTool) Parameters() json.RawMessage {
	return append(json.RawMessage(nil), querySpendingSchema...)
}

// AccessMode 返回只读模式，不产生任何数据库写入。
func (*QuerySpendingTool) AccessMode() AccessMode { return AccessReadOnly }

// Execute 禁止由通用 Dispatcher 直接执行，因为查询必须绑定当前登录用户。
func (*QuerySpendingTool) Execute(context.Context, json.RawMessage) (json.RawMessage, error) {
	return nil, fmt.Errorf("%w：%s", ErrContextualToolNotExecutable, ToolNameQuerySpending)
}
