package config

import (
	"strings"
	"testing"
	"time"
)

func values(overrides map[string]string) func(string) (string, bool) {
	base := map[string]string{"DB_PASSWORD": "test-password"}
	for key, value := range overrides {
		base[key] = value
	}
	return func(key string) (string, bool) {
		value, ok := base[key]
		return value, ok
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := LoadFrom(values(nil))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Environment != "development" || cfg.HTTPAddr != ":8080" || cfg.DB.Port != 5432 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.DB.MaxConns != 8 || cfg.DB.ConnectTimeout != 30*time.Second || cfg.ShutdownTimeout != 10*time.Second {
		t.Fatalf("unexpected timeout/pool defaults: %+v", cfg)
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := LoadFrom(values(map[string]string{
		"APP_ENV":            "production",
		"LOG_LEVEL":          "DEBUG",
		"APP_TIMEZONE":       "UTC",
		"HTTP_ADDR":          "127.0.0.1:9090",
		"DB_HOST":            "postgres.internal",
		"DB_PORT":            "6543",
		"DB_USER":            "service",
		"DB_PASSWORD":        "not-logged",
		"DB_NAME":            "ledger_prod",
		"DB_SSLMODE":         "require",
		"DB_MAX_CONNS":       "16",
		"DB_CONNECT_TIMEOUT": "45s",
		"DB_HEALTH_TIMEOUT":  "1500ms",
		"SHUTDOWN_TIMEOUT":   "7s",
	}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Environment != "production" || cfg.LogLevel != "debug" || cfg.DB.Host != "postgres.internal" {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
	if cfg.DB.Port != 6543 || cfg.DB.MaxConns != 16 || cfg.DB.HealthTimeout != 1500*time.Millisecond {
		t.Fatalf("numeric/duration overrides not applied: %+v", cfg.DB)
	}
}

func TestValidationRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name      string
		overrides map[string]string
		want      string
	}{
		{name: "missing password", overrides: map[string]string{"DB_PASSWORD": ""}, want: "DB_PASSWORD"},
		{name: "invalid environment", overrides: map[string]string{"APP_ENV": "staging"}, want: "APP_ENV"},
		{name: "invalid log level", overrides: map[string]string{"LOG_LEVEL": "trace"}, want: "LOG_LEVEL"},
		{name: "invalid timezone", overrides: map[string]string{"APP_TIMEZONE": "Mars/Olympus"}, want: "APP_TIMEZONE"},
		{name: "zero port", overrides: map[string]string{"DB_PORT": "0"}, want: "DB_PORT"},
		{name: "invalid port", overrides: map[string]string{"DB_PORT": "70000"}, want: "DB_PORT"},
		{name: "invalid max connections", overrides: map[string]string{"DB_MAX_CONNS": "0"}, want: "DB_MAX_CONNS"},
		{name: "invalid duration", overrides: map[string]string{"DB_CONNECT_TIMEOUT": "soon"}, want: "DB_CONNECT_TIMEOUT"},
		{name: "negative shutdown", overrides: map[string]string{"SHUTDOWN_TIMEOUT": "-1s"}, want: "timeouts"},
		{name: "invalid ssl mode", overrides: map[string]string{"DB_SSLMODE": "sometimes"}, want: "DB_SSLMODE"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadFrom(values(tc.overrides))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestConnectionStringEscapesCredentials(t *testing.T) {
	db := Database{
		Host: "127.0.0.1", Port: 5432, User: "ledger@example", Password: "p@ss:/?# word", Name: "ledger db", SSLMode: "disable",
	}
	got := db.ConnectionString()
	if strings.Contains(got, "p@ss:/?# word") {
		t.Fatalf("password was not escaped: %s", got)
	}
	if !strings.HasPrefix(got, "postgres://ledger%40example:") || !strings.Contains(got, "sslmode=disable") {
		t.Fatalf("unexpected connection string: %s", got)
	}
}
