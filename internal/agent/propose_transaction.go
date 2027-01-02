package agent

import (
	"context"
	"encoding/json"
	"fmt"
)

// ToolNameProposeTransaction 是生成收支待确认提议的工具名称。
const ToolNameProposeTransaction = "propose_transaction"

var proposeTransactionSchema = json.RawMessage(`{
	"type":"object",
	"properties":{
		"entry_type":{
			"type":"string",
			"enum":["expense","income"],
			"description":"收支类型：expense 表示支出，income 表示收入；用户未明确说明时省略，由后端默认支出。"
		},
		"amount":{
			"type":"string",
			"pattern":"^[0-9]+(\\.[0-9]{1,2})?$",
			"description":"正的十进制金额字符串，最多两位小数，例如 28.50；用户没有提供金额时必须省略，不能猜测或编造。"
		},
		"category_code":{
			"type":"string",
			"enum":["food","transport","shopping","housing","entertainment","medical","learning","other_expense","salary","bonus","investment","other_income"],
			"description":"分类 code；用户未说明分类时可以省略，由后端按收支类型使用其他分类。"
		},
		"payment_method_code":{
			"type":"string",
			"enum":["wechat","alipay","bank_card","cash"],
			"description":"支付方式 code；用户未说明支付方式时可以省略，由后端使用默认支付方式。"
		},
		"occurred_at":{
			"type":"string",
			"description":"仅当用户明确给出或可以确定换算具体日期时，填写带时区的 RFC3339 时间；用户只说“上周”“月底”“前几天”等模糊日期时不要猜测，也不要填写本字段，应改用 date_text。用户完全没提日期时两者都省略，由后端使用当前业务时间。"
		},
		"date_text":{
			"type":"string",
			"maxLength":100,
			"description":"用户提到日期但无法确定具体自然日时，保存其原始模糊表达，例如“上周五”“月底”“前几天”；此时不要填写 occurred_at。日期已明确换算时省略本字段。"
		},
		"time_hint":{
			"type":"string",
			"enum":["exact","unspecified","morning","noon","afternoon","evening","night"],
			"description":"时间精度提示。用户给出具体时分时用 exact；只确定日期、未给时段时用 unspecified；只说早上/中午/下午/晚上/深夜时分别用 morning/noon/afternoon/evening/night。后端会统一映射锚点：08:00/12:00/15:00/18:00/21:00，只有日期用 12:00。"
		},
		"note":{
			"type":"string",
			"maxLength":500,
			"description":"用户明确表达的交易备注，最多 500 个字符；不要编造用户未提供的信息。"
		}
	},
	"additionalProperties":false
}`)

// ProposeTransactionTool 是暴露给模型的交易提议工具定义。
// 它只实现元数据契约，不负责写数据库，也不能由只读 Dispatcher 自动执行。
type ProposeTransactionTool struct{}

// NewProposeTransactionTool 创建交易提议工具描述。
func NewProposeTransactionTool() *ProposeTransactionTool {
	return &ProposeTransactionTool{}
}

// Name 返回工具名称。
func (*ProposeTransactionTool) Name() string {
	return ToolNameProposeTransaction
}

// Description 返回给模型的工具用途说明。
func (*ProposeTransactionTool) Description() string {
	return "根据用户的自然语言生成一笔真实收入或消费支出的待确认草稿。只负责提出交易，不代表已经入账；不能确认支付，也不能直接修改或删除流水。借款、还款、垫付、报销、AA 回款、账户间转账不属于普通收支，没有确认记账口径前不要调用本工具。缺少金额时不要猜测，可以省略 amount 以获得追问结果。"
}

// Parameters 返回参数 JSON Schema 的副本。
func (*ProposeTransactionTool) Parameters() json.RawMessage {
	return append(json.RawMessage(nil), proposeTransactionSchema...)
}

// AccessMode 返回写提议模式，表明该工具不能由只读调度器执行。
func (*ProposeTransactionTool) AccessMode() AccessMode {
	return AccessWriteProposal
}

// Execute 禁止直接执行。写提议必须由 AgentService 路由到 ProposalService。
func (*ProposeTransactionTool) Execute(context.Context, json.RawMessage) (json.RawMessage, error) {
	return nil, fmt.Errorf("%w：%s", ErrWriteProposalNotExecutable, ToolNameProposeTransaction)
}
