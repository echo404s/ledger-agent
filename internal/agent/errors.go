package agent

import (
	"errors"
	"fmt"
)

// ToolErrorCode 是工具调度结果中稳定、可供模型和调用方判断的错误码。
type ToolErrorCode string

const (
	ToolErrorNotFound       ToolErrorCode = "tool_not_found"
	ToolErrorNotAllowed     ToolErrorCode = "tool_not_allowed"
	ToolErrorInvalidArgs    ToolErrorCode = "invalid_arguments"
	ToolErrorTimeout        ToolErrorCode = "tool_timeout"
	ToolErrorCanceled       ToolErrorCode = "tool_canceled"
	ToolErrorPanicked       ToolErrorCode = "tool_panicked"
	ToolErrorExecution      ToolErrorCode = "tool_execution_failed"
	ToolErrorResultTooLarge ToolErrorCode = "tool_result_too_large"
	ToolErrorInvalidJSON    ToolErrorCode = "tool_result_invalid_json"
	// ToolErrorProposalRejected 表示写提议被业务规则拒绝，例如已有待确认动作。
	ToolErrorProposalRejected ToolErrorCode = "proposal_rejected"
	// ToolErrorProposalUnavailable 表示写提议处理器或运行上下文尚未接入。
	ToolErrorProposalUnavailable ToolErrorCode = "proposal_unavailable"
	// ToolErrorQueryUnavailable 表示需要用户上下文的只读查询服务尚未接入。
	ToolErrorQueryUnavailable ToolErrorCode = "query_unavailable"
)

var (
	// ErrInvalidTool 表示传入的工具不符合契约。
	ErrInvalidTool = errors.New("工具定义无效")
	// ErrInvalidToolName 表示工具名称不符合命名规则。
	ErrInvalidToolName = errors.New("工具名称无效")
	// ErrDuplicateTool 表示注册表中已存在同名工具。
	ErrDuplicateTool = errors.New("工具名称已存在")
	// ErrInvalidSchema 表示工具参数 Schema 不合法或使用了未支持的关键字。
	ErrInvalidSchema = errors.New("工具参数 Schema 无效")
	// ErrInvalidArguments 表示模型生成的工具参数未通过 Schema 校验。
	ErrInvalidArguments = errors.New("工具参数校验失败")
	// ErrToolNotFound 表示注册表中不存在指定工具。
	ErrToolNotFound = errors.New("工具不存在")
	// ErrWriteProposalNotExecutable 表示写提议工具必须由应用服务处理，不能直接执行。
	ErrWriteProposalNotExecutable = errors.New("写提议工具不能直接执行")
	// ErrContextualToolNotExecutable 表示需要当前用户上下文的工具必须由 AgentService 路由执行。
	ErrContextualToolNotExecutable = errors.New("需要用户上下文的工具不能由通用调度器直接执行")
)

// ArgumentError 保存参数校验失败的位置和原因，位置采用 JSON Pointer 形式。
type ArgumentError struct {
	Path    string
	Message string
}

// Error 返回带参数路径的中文错误说明。
func (e *ArgumentError) Error() string {
	if e == nil {
		return ErrInvalidArguments.Error()
	}
	if e.Path == "" {
		return e.Message
	}
	return fmt.Sprintf("%s：%s", e.Path, e.Message)
}

// Unwrap 使参数校验错误可以通过 errors.Is 匹配 ErrInvalidArguments。
func (e *ArgumentError) Unwrap() error {
	return ErrInvalidArguments
}
