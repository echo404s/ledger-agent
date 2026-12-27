package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config contains the process-level settings required by the server.
// Values come from environment variables so the same binary works locally,
// in Docker Compose, and in CI without environment-specific files.
type Config struct {
	Environment     string
	LogLevel        string
	Timezone        string
	HTTPAddr        string
	DB              Database
	ShutdownTimeout time.Duration
}

// Database describes how the application connects to PostgreSQL.
type Database struct {
	Host           string
	Port           uint16
	User           string
	Password       string
	Name           string
	SSLMode        string
	MaxConns       int32
	ConnectTimeout time.Duration
	HealthTimeout  time.Duration
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads configuration from a caller-supplied environment lookup.
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	cfg := Config{
		Environment: envOrDefault(lookup, "APP_ENV", "development"),
		LogLevel:    strings.ToLower(envOrDefault(lookup, "LOG_LEVEL", "info")),
		Timezone:    envOrDefault(lookup, "APP_TIMEZONE", "Asia/Shanghai"),
		HTTPAddr:    envOrDefault(lookup, "HTTP_ADDR", ":8080"),
		DB: Database{
			Host:     envOrDefault(lookup, "DB_HOST", "127.0.0.1"),
			User:     envOrDefault(lookup, "DB_USER", "ledger"),
			Password: envPassword(lookup, "DB_PASSWORD"),
			Name:     envOrDefault(lookup, "DB_NAME", "ledger"),
			SSLMode:  envOrDefault(lookup, "DB_SSLMODE", "disable"),
		},
	}

	var err error
	if cfg.DB.Port, err = parseUint16(lookup, "DB_PORT", 5432); err != nil {
		return Config{}, err
	}
	if cfg.DB.MaxConns, err = parseInt32(lookup, "DB_MAX_CONNS", 8); err != nil {
		return Config{}, err
	}
	if cfg.DB.ConnectTimeout, err = parseDuration(lookup, "DB_CONNECT_TIMEOUT", 30*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.DB.HealthTimeout, err = parseDuration(lookup, "DB_HEALTH_TIMEOUT", 2*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = parseDuration(lookup, "SHUTDOWN_TIMEOUT", 10*time.Second); err != nil {
		return Config{}, err
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks cross-field and bounded-value constraints.
func (c Config) Validate() error {
	switch c.Environment {
	case "development", "test", "production":
	default:
		return fmt.Errorf("APP_ENV must be development, test, or production")
	}

	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("LOG_LEVEL must be debug, info, warn, or error")
	}

	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("APP_TIMEZONE: %w", err)
	}
	if strings.TrimSpace(c.HTTPAddr) == "" {
		return fmt.Errorf("HTTP_ADDR must not be empty")
	}
	if strings.TrimSpace(c.DB.Host) == "" {
		return fmt.Errorf("DB_HOST must not be empty")
	}
	if c.DB.Port == 0 {
		return fmt.Errorf("DB_PORT must be between 1 and 65535")
	}
	if strings.TrimSpace(c.DB.User) == "" {
		return fmt.Errorf("DB_USER must not be empty")
	}
	if c.DB.Password == "" {
		return fmt.Errorf("DB_PASSWORD must not be empty")
	}
	if strings.TrimSpace(c.DB.Name) == "" {
		return fmt.Errorf("DB_NAME must not be empty")
	}
	switch c.DB.SSLMode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf("DB_SSLMODE is invalid")
	}
	if c.DB.MaxConns < 1 || c.DB.MaxConns > 100 {
		return fmt.Errorf("DB_MAX_CONNS must be between 1 and 100")
	}
	if c.DB.ConnectTimeout <= 0 || c.DB.HealthTimeout <= 0 || c.ShutdownTimeout <= 0 {
		return fmt.Errorf("timeouts must be positive durations")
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

func envOrDefault(lookup func(string) (string, bool), key, fallback string) string {
	if value, ok := lookup(key); ok && strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	return fallback
}

func envPassword(lookup func(string) (string, bool), key string) string {
	value, _ := lookup(key)
	return value
}

func parseDuration(lookup func(string) (string, bool), key string, fallback time.Duration) (time.Duration, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return value, nil
}

func parseUint16(lookup func(string) (string, bool), key string, fallback uint16) (uint16, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	value, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 16)
	if err != nil || value == 0 {
		return 0, fmt.Errorf("%s must be an integer between 1 and 65535", key)
	}
	return uint16(value), nil
}

func parseInt32(lookup func(string) (string, bool), key string, fallback int32) (int32, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", key)
	}
	return int32(value), nil
}
