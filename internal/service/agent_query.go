package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/echo404/ledger-agent/internal/agent"
	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/llm"
)

// dispatchQuerySpending 校验只读工具参数，并注入当前用户执行确定性统计。
func (s *AgentService) dispatchQuerySpending(ctx context.Context, userID string, call llm.ToolCall, registered agent.RegisteredTool) agent.ToolResult {
	if s.queries == nil || !validUUID(userID) {
		return proposalToolError(call.ID, agent.ToolErrorQueryUnavailable, "当前运行缺少确定性支出统计上下文")
	}
	if err := registered.Schema().Validate(call.Arguments); err != nil {
		return proposalToolError(call.ID, agent.ToolErrorInvalidArgs, err.Error())
	}
	var args domain.QuerySpendingArguments
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return proposalToolError(call.ID, agent.ToolErrorInvalidArgs, "支出查询参数无法解析")
	}
	summary, err := s.queries.QuerySpending(ctx, userID, biztime.Period(args.Period), args.CategoryCode)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidInput) {
			return proposalToolError(call.ID, agent.ToolErrorInvalidArgs, err.Error())
		}
		return proposalToolError(call.ID, agent.ToolErrorExecution, "支出统计查询失败")
	}
	content, err := json.Marshal(summary)
	if err != nil {
		return proposalToolError(call.ID, agent.ToolErrorExecution, "支出统计结果编码失败")
	}
	return agent.ToolResult{ToolCallID: call.ID, Content: string(content)}
}
