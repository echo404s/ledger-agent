// Package config loads and validates application settings from YAML files.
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

// Config contains the process-level settings required by the server.
type Config struct {
	Environment     string        `yaml:"environment"`
	LogLevel        string        `yaml:"log_level"`
	Timezone        string        `yaml:"timezone"`
	HTTP            HTTP          `yaml:"http"`
	Database        Database      `yaml:"database"`
	Auth            Auth          `yaml:"auth"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout"`
}

// Auth controls server-side login sessions and their cookie attributes.
type Auth struct {
	SessionTTL     time.Duration `yaml:"session_ttl"`
	CookieSecure   bool          `yaml:"cookie_secure"`
	CookieSameSite string        `yaml:"cookie_same_site"`
}

// HTTP describes the listening address and server-side timeouts.
type HTTP struct {
	Addr              string        `yaml:"addr"`
	ReadHeaderTimeout time.Duration `yaml:"read_header_timeout"`
	ReadTimeout       time.Duration `yaml:"read_timeout"`
	WriteTimeout      time.Duration `yaml:"write_timeout"`
	IdleTimeout       time.Duration `yaml:"idle_timeout"`
}

// Database describes how the application connects to PostgreSQL.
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

// Load decodes one YAML configuration file, rejects unknown fields and extra
// documents, and validates the resulting configuration.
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

	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("validate config file %q: %w", path, err)
	}
	return cfg, nil
}

// Validate checks required fields and bounded values.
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
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown_timeout must be a positive duration")
	}
	return nil
}

// ConnectionString returns a PostgreSQL URL with credentials safely escaped.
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
