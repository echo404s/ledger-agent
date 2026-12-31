// Package agent 提供模型工具契约、注册校验与后续 Agent 编排所需的基础能力。
package agent

import (
	"context"
	"encoding/json"
	"time"
)

// AccessMode 表示工具被自动调度时的访问权限。
type AccessMode string

const (
	// AccessReadOnly 表示无副作用的只读工具，可以被调度器自动执行。
	AccessReadOnly AccessMode = "read_only"
	// AccessWriteProposal 表示仅生成待确认提议的写工具，不得由只读调度器自动执行。
	AccessWriteProposal AccessMode = "write_proposal"
)

// Valid 判断访问模式是否为已定义的取值。
func (m AccessMode) Valid() bool {
	return m == AccessReadOnly || m == AccessWriteProposal
}

// Tool 是应用层工具的统一契约。
// Parameters 返回描述 arguments 的 JSON Schema；Execute 接收已通过 Schema 校验的参数并返回合法 JSON。
type Tool interface {
	Name() string
	Description() string
	Parameters() json.RawMessage
	AccessMode() AccessMode
	Execute(ctx context.Context, arguments json.RawMessage) (json.RawMessage, error)
}

// ToolResult 是调度器回填给模型的统一工具结果。
type ToolResult struct {
	ToolCallID string
	Content    string
	IsError    bool
	ErrorCode  ToolErrorCode
	Duration   time.Duration
}
