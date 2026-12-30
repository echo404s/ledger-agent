// Package config 从 YAML 文件加载并校验应用配置。
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"gopkg.in/yaml.v3"
)

// Config 保存服务进程所需的全部配置。
type Config struct {
	Environment     string        `yaml:"environment"`
	LogLevel        string        `yaml:"log_level"`
	Timezone        string        `yaml:"timezone"`
	HTTP            HTTP          `yaml:"http"`
	Database        Database      `yaml:"database"`
	Auth            Auth          `yaml:"auth"`
	LLM             LLM           `yaml:"llm"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout"`
}

// Auth 控制服务端登录会话及会话 Cookie 属性。
type Auth struct {
	SessionTTL     time.Duration `yaml:"session_ttl"`
	CookieSecure   bool          `yaml:"cookie_secure"`
	CookieSameSite string        `yaml:"cookie_same_site"`
}

// HTTP 描述监听地址和服务端超时。
type HTTP struct {
	Addr              string        `yaml:"addr"`
	ReadHeaderTimeout time.Duration `yaml:"read_header_timeout"`
	ReadTimeout       time.Duration `yaml:"read_timeout"`
	WriteTimeout      time.Duration `yaml:"write_timeout"`
	IdleTimeout       time.Duration `yaml:"idle_timeout"`
}

// Database 描述 PostgreSQL 连接与连接池配置。
type Database struct {
	Host           string        `yaml:"host"`
	Port           uint16        `yaml:"port"`
	User           string        `yaml:"user"`
	Password       string        `yaml:"password"`
	Name           string        `yaml:"name"`
	SSLMode        string        `yaml:"ssl_mode"`
	MaxConns       int32         `yaml:"max_connections"`
	ConnectTimeout time.Duration `yaml:"connect_timeout"`
	HealthTimeout  time.Duration `yaml:"health_timeout"`
}

// LLM 描述模型供应商、协议地址、凭据和单次调用限制。
type LLM struct {
	Provider         string        `yaml:"provider"`
	BaseURL          string        `yaml:"base_url"`
	APIKey           string        `yaml:"api_key"`
	Model            string        `yaml:"model"`
	RequestTimeout   time.Duration `yaml:"request_timeout"`
	MaxResponseBytes int64         `yaml:"max_response_bytes"`
}

const (
	// LLMProviderFake 表示使用不访问网络的脚本化假模型。
	LLMProviderFake = "fake"
	// LLMProviderDeepSeek 表示使用 DeepSeek 兼容接口。
	LLMProviderDeepSeek = "deepseek"
	// DefaultLLMProvider 是未显式配置 provider 时的默认供应商。
	DefaultLLMProvider = LLMProviderDeepSeek

	minLLMResponseBytes = 1024
	maxLLMResponseBytes = 64 * 1024 * 1024
)

// Load 读取单个 YAML 配置文件，拒绝未知字段和额外文档，并校验最终配置。
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config file %q: %w", path, err)
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config file %q: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return Config{}, fmt.Errorf("config file %q must contain exactly one YAML document", path)
		}
		return Config{}, fmt.Errorf("decode config file %q: %w", path, err)
	}

	cfg.Environment = strings.TrimSpace(cfg.Environment)
	cfg.LogLevel = strings.ToLower(strings.TrimSpace(cfg.LogLevel))
	cfg.Timezone = strings.TrimSpace(cfg.Timezone)
	cfg.HTTP.Addr = strings.TrimSpace(cfg.HTTP.Addr)
	cfg.Database.Host = strings.TrimSpace(cfg.Database.Host)
	cfg.Database.User = strings.TrimSpace(cfg.Database.User)
	cfg.Database.Name = strings.TrimSpace(cfg.Database.Name)
	cfg.Database.SSLMode = strings.ToLower(strings.TrimSpace(cfg.Database.SSLMode))
	cfg.LLM.Provider = strings.ToLower(strings.TrimSpace(cfg.LLM.Provider))
	if cfg.LLM.Provider == "" {
		cfg.LLM.Provider = DefaultLLMProvider
	}
	cfg.LLM.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.LLM.BaseURL), "/")
	cfg.LLM.APIKey = strings.TrimSpace(cfg.LLM.APIKey)
	cfg.LLM.Model = strings.TrimSpace(cfg.LLM.Model)

	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("validate config file %q: %w", path, err)
	}
	return cfg, nil
}

// Validate 检查必填字段、取值范围及环境相关约束。
func (c Config) Validate() error {
	switch c.Environment {
	case "development", "test", "production":
	default:
		return fmt.Errorf("environment must be development, test, or production")
	}

	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log_level must be debug, info, warn, or error")
	}

	if c.Timezone == "" {
		return fmt.Errorf("timezone must not be empty")
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("timezone: %w", err)
	}
	if c.HTTP.Addr == "" {
		return fmt.Errorf("http.addr must not be empty")
	}
	if c.HTTP.ReadHeaderTimeout <= 0 || c.HTTP.ReadTimeout <= 0 || c.HTTP.WriteTimeout <= 0 || c.HTTP.IdleTimeout <= 0 {
		return fmt.Errorf("http timeouts must be positive durations")
	}
	if c.Database.Host == "" {
		return fmt.Errorf("database.host must not be empty")
	}
	if c.Database.Port == 0 {
		return fmt.Errorf("database.port must be between 1 and 65535")
	}
	if c.Database.User == "" {
		return fmt.Errorf("database.user must not be empty")
	}
	if c.Database.Password == "" {
		return fmt.Errorf("database.password must not be empty")
	}
	if c.Database.Name == "" {
		return fmt.Errorf("database.name must not be empty")
	}
	switch c.Database.SSLMode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf("database.ssl_mode is invalid")
	}
	if c.Database.MaxConns < 1 || c.Database.MaxConns > 100 {
		return fmt.Errorf("database.max_connections must be between 1 and 100")
	}
	if c.Database.ConnectTimeout <= 0 || c.Database.HealthTimeout <= 0 {
		return fmt.Errorf("database timeouts must be positive durations")
	}
	if c.Auth.SessionTTL <= 0 {
		return fmt.Errorf("auth.session_ttl must be a positive duration")
	}
	switch c.Auth.CookieSameSite {
	case "lax", "strict", "none":
	default:
		return fmt.Errorf("auth.cookie_same_site must be lax, strict, or none")
	}
	if c.Auth.CookieSameSite == "none" && !c.Auth.CookieSecure {
		return fmt.Errorf("auth.cookie_secure must be true when cookie_same_site is none")
	}
	if err := c.LLM.Validate(c.Environment); err != nil {
		return err
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown_timeout must be a positive duration")
	}
	return nil
}

// Validate 校验模型配置及当前环境是否允许使用该供应商。
func (l LLM) Validate(environment string) error {
	switch l.Provider {
	case LLMProviderFake:
		if environment == "production" {
			return fmt.Errorf("llm.provider fake is not allowed in production")
		}
	case LLMProviderDeepSeek:
		if l.APIKey == "" {
			return fmt.Errorf("llm.api_key must not be empty when llm.provider is deepseek")
		}
		parsed, err := url.Parse(l.BaseURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return fmt.Errorf("llm.base_url must be an absolute http or https URL")
		}
	default:
		return fmt.Errorf("llm.provider must be fake or deepseek")
	}
	if l.Model == "" {
		return fmt.Errorf("llm.model must not be empty")
	}
	if l.RequestTimeout <= 0 {
		return fmt.Errorf("llm.request_timeout must be a positive duration")
	}
	if l.MaxResponseBytes < minLLMResponseBytes || l.MaxResponseBytes > maxLLMResponseBytes {
		return fmt.Errorf("llm.max_response_bytes must be between %d and %d", minLLMResponseBytes, maxLLMResponseBytes)
	}
	return nil
}

// ConnectionString 返回凭据已正确转义的 PostgreSQL URL。
func (d Database) ConnectionString() string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(d.User, d.Password),
		Host:   net.JoinHostPort(d.Host, strconv.Itoa(int(d.Port))),
		Path:   d.Name,
	}
	q := u.Query()
	q.Set("sslmode", d.SSLMode)
	u.RawQuery = q.Encode()
	return u.String()
}
