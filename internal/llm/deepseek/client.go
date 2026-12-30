package deepseek

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/echo404/ledger-agent/internal/llm"
)

const (
	minResponseBytes = 1024
	maxResponseBytes = 64 * 1024 * 1024
)

// Config 是 DeepSeek 客户端独立于 YAML 配置的构造参数。
type Config struct {
	BaseURL          string
	APIKey           string
	DefaultModel     string
	RequestTimeout   time.Duration
	MaxResponseBytes int64
}

// Client 是 DeepSeek 兼容模型接口的客户端实现。
type Client struct {
	endpoint         string
	apiKey           string
	defaultModel     string
	requestTimeout   time.Duration
	maxResponseBytes int64
	httpClient       *http.Client
	now              func() time.Time
}

var _ llm.Client = (*Client)(nil)

// NewClient 校验配置并构造 DeepSeek 客户端。
func NewClient(config Config) (*Client, error) {
	baseURL := strings.TrimSpace(config.BaseURL)
	if baseURL == "" {
		return nil, invalidRequestError("base_url 不能为空")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, invalidRequestError("base_url 必须是绝对 HTTP 或 HTTPS URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, invalidRequestError("base_url 不能包含用户信息、查询参数或片段")
	}
	apiKey := strings.TrimSpace(config.APIKey)
	if apiKey == "" {
		return nil, invalidRequestError("api_key 不能为空")
	}
	defaultModel := strings.TrimSpace(config.DefaultModel)
	if defaultModel == "" {
		return nil, invalidRequestError("默认模型名称不能为空")
	}
	if config.RequestTimeout <= 0 {
		return nil, invalidRequestError("request_timeout 必须为正时长")
	}
	if config.MaxResponseBytes < minResponseBytes || config.MaxResponseBytes > maxResponseBytes {
		return nil, invalidRequestError("max_response_bytes 必须在 %d 到 %d 之间", minResponseBytes, maxResponseBytes)
	}

	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/chat/completions"
	parsed.RawPath = ""
	return &Client{
		endpoint:         parsed.String(),
		apiKey:           apiKey,
		defaultModel:     defaultModel,
		requestTimeout:   config.RequestTimeout,
		maxResponseBytes: config.MaxResponseBytes,
		httpClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now: time.Now,
	}, nil
}

// Complete 是 llm.Client 的占位实现，后续步骤会在这里接入 HTTP 调用与响应解析。
func (c *Client) Complete(_ context.Context, _ llm.Request) (llm.Response, error) {
	return llm.Response{}, llm.NewError(llm.KindUnknown, providerName, "HTTP 调用与响应解析尚未实现", nil)
}
