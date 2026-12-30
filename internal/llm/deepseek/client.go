package deepseek

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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

var errResponseTooLarge = errors.New("模型响应体超过大小上限")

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

// Complete 完成一次非流式 DeepSeek 模型调用：
// 构造请求、发送 HTTP POST、有界读取响应、映射上游错误并解析成功响应。
func (c *Client) Complete(ctx context.Context, request llm.Request) (llm.Response, error) {
	upstreamRequest, err := buildChatCompletionRequest(request, c.defaultModel)
	if err != nil {
		return llm.Response{}, err
	}
	body, err := json.Marshal(upstreamRequest)
	if err != nil {
		return llm.Response{}, llm.NewError(llm.KindInvalidRequest, providerName, "序列化上游请求失败", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, c.requestTimeout)
	defer cancel()
	httpRequest, err := http.NewRequestWithContext(callCtx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return llm.Response{}, llm.NewError(llm.KindInvalidRequest, providerName, "创建模型 HTTP 请求失败", err)
	}
	httpRequest.Header.Set("Authorization", "Bearer "+c.apiKey)
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")
	httpRequest.Header.Set("User-Agent", "ledger-agent")

	httpResponse, err := c.httpClient.Do(httpRequest)
	if err != nil {
		return llm.Response{}, classifyTransportError(ctx, callCtx, err)
	}
	defer httpResponse.Body.Close()

	body, err = readBoundedBody(httpResponse.Body, c.maxResponseBytes)
	if err != nil {
		if errors.Is(err, errResponseTooLarge) {
			return llm.Response{}, llm.NewError(llm.KindProtocol, providerName, err.Error(), err)
		}
		return llm.Response{}, classifyTransportError(ctx, callCtx, err)
	}
	if httpResponse.StatusCode < http.StatusOK || httpResponse.StatusCode >= http.StatusMultipleChoices {
		return llm.Response{}, mapHTTPError(httpResponse.StatusCode, httpResponse.Header, body, c.now())
	}

	var upstreamResponse chatCompletionResponse
	if err := json.Unmarshal(body, &upstreamResponse); err != nil {
		return llm.Response{}, llm.NewError(llm.KindProtocol, providerName, "解析模型响应 JSON 失败", err)
	}
	response, err := convertChatCompletionResponse(upstreamResponse)
	if err != nil {
		return llm.Response{}, err
	}
	if response.ProviderRequestID == "" {
		response.ProviderRequestID = extractRequestID(httpResponse.Header)
	}
	return response, nil
}

// readBoundedBody 最多读取 maxBytes 字节，并多读一个字节用于判断是否超限。
func readBoundedBody(reader io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: 上限为 %d 字节", errResponseTooLarge, maxBytes)
	}
	return data, nil
}

// classifyTransportError 将 HTTP 发送或响应读取阶段的错误转换为结构化模型错误。
// 分类顺序为取消、超时、TLS 证书配置、网络错误和未知错误。
func classifyTransportError(parent context.Context, call context.Context, err error) *llm.Error {
	if errors.Is(err, context.Canceled) || errors.Is(parent.Err(), context.Canceled) {
		return llm.NewError(llm.KindCanceled, providerName, "模型调用已取消", err)
	}
	var netErr net.Error
	isNetError := errors.As(err, &netErr)
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(call.Err(), context.DeadlineExceeded) ||
		(errors.Is(parent.Err(), context.DeadlineExceeded)) ||
		(isNetError && netErr.Timeout()) {
		return llm.NewError(llm.KindTimeout, providerName, "模型调用超时", err)
	}
	if isTLSConfigurationError(err) {
		return llm.NewError(llm.KindInvalidRequest, providerName, "TLS 证书验证失败", err)
	}
	if isNetError || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return llm.NewError(llm.KindNetwork, providerName, "模型调用网络错误", err)
	}
	return llm.NewError(llm.KindUnknown, providerName, "模型调用未知传输错误", err)
}

// isTLSConfigurationError 判断错误是否由证书不受信任、主机名不匹配或证书内容无效引起。
func isTLSConfigurationError(err error) bool {
	var unknownAuthority x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthority) {
		return true
	}
	var hostnameError x509.HostnameError
	if errors.As(err, &hostnameError) {
		return true
	}
	var certificateInvalid x509.CertificateInvalidError
	return errors.As(err, &certificateInvalid)
}
