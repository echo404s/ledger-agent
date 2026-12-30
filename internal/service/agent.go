package service

import "github.com/echo404/ledger-agent/internal/llm"

// AgentService 是后续对话式记账 Agent 的应用服务。
// 当前阶段只负责接收组合根注入的模型客户端，Agent Loop 和工具编排将在后续阶段实现。
type AgentService struct {
	client llm.Client
}

// NewAgentService 使用指定的模型客户端构造 Agent 服务。
func NewAgentService(client llm.Client) *AgentService {
	return &AgentService{client: client}
}
