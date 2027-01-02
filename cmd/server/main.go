package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/agent"
	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/config"
	"github.com/echo404/ledger-agent/internal/dao"
	"github.com/echo404/ledger-agent/internal/handler"
	"github.com/echo404/ledger-agent/internal/llm"
	"github.com/echo404/ledger-agent/internal/llm/deepseek"
	"github.com/echo404/ledger-agent/internal/llm/fake"
	"github.com/echo404/ledger-agent/internal/router"
	"github.com/echo404/ledger-agent/internal/service"
)

// version 可以在构建时通过 -ldflags "-X main.version=..." 覆盖。
var version = "dev"

// application 保存由组合根装配、供各 Handler 使用的应用服务。
type application struct {
	healthService *service.HealthService
	ledgerService *service.LedgerService
	authService   *service.AuthService
	agentService  *service.AgentService
}

func main() {
	configPath := flag.String("config", "configs/dev/config.yaml", "path to the YAML configuration file")
	flag.Parse()
	if err := run(*configPath); err != nil {
		slog.Error("server stopped with error", "error", err)
		os.Exit(1)
	}
}

func run(configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	logger := newLogger(cfg)
	slog.SetDefault(logger)
	clock, err := biztime.New(cfg.Timezone)
	if err != nil {
		return fmt.Errorf("load business timezone: %w", err)
	}
	modelClient, err := newModelClient(cfg.LLM)
	if err != nil {
		return err
	}
	logger.Info("model client initialized", "provider", cfg.LLM.Provider, "model", cfg.LLM.Model)
	toolRegistry := agent.NewRegistry()
	if err := toolRegistry.Register(agent.NewProposeTransactionTool()); err != nil {
		return fmt.Errorf("register propose_transaction tool: %w", err)
	}
	if err := toolRegistry.Register(agent.NewQuerySpendingTool()); err != nil {
		return fmt.Errorf("register query_spending tool: %w", err)
	}
	toolDispatcher, err := agent.NewDispatcher(toolRegistry, agent.DefaultDispatcherConfig())
	if err != nil {
		return fmt.Errorf("create tool dispatcher: %w", err)
	}

	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}

	appCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	postgres, err := dao.OpenPostgres(appCtx, cfg.Database, logger)
	if err != nil {
		return err
	}
	defer postgres.Close()

	migrationCtx, cancelMigration := context.WithTimeout(appCtx, cfg.Database.ConnectTimeout)
	schemaVersion, err := postgres.Migrate(migrationCtx)
	cancelMigration()
	if err != nil {
		return fmt.Errorf("run database migrations: %w", err)
	}
	logger.Info("database migrations ready", "schema_version", schemaVersion)

	proposalNormalizer, err := service.NewTransactionProposalNormalizer(clock)
	if err != nil {
		return fmt.Errorf("create transaction proposal normalizer: %w", err)
	}
	proposalService, err := service.NewTransactionProposalService(postgres, proposalNormalizer, 24*time.Hour, 24*time.Hour)
	if err != nil {
		return fmt.Errorf("create transaction proposal service: %w", err)
	}
	ledgerService := service.NewLedgerService(postgres, clock, 24*time.Hour)
	agentService, err := service.NewAgentService(
		modelClient,
		toolRegistry,
		toolDispatcher,
		service.DefaultAgentConfig(),
		service.WithProposalSupport(proposalService, postgres),
		service.WithBusinessClock(clock),
		service.WithSpendingQuerySupport(ledgerService),
	)
	if err != nil {
		return fmt.Errorf("create agent service: %w", err)
	}

	services := &application{
		healthService: service.NewHealthService(postgres, cfg.Database.HealthTimeout),
		ledgerService: ledgerService,
		authService:   service.NewAuthService(postgres, cfg.Auth.SessionTTL),
		agentService:  agentService,
	}
	healthHandler := handler.NewHealthHandler(version, services.healthService)
	ledgerHandler := handler.NewLedgerHandler(services.ledgerService)
	authHandler := handler.NewAuthHandler(services.authService, handler.AuthHandlerConfig{
		CookieSecure:   cfg.Auth.CookieSecure,
		CookieSameSite: cfg.Auth.CookieSameSite,
	})
	agentHandler := handler.NewAgentHandler(services.agentService, logger)
	httpRouter := router.New(router.Dependencies{Health: healthHandler, Ledger: ledgerHandler, Auth: authHandler, Agent: agentHandler})
	server := &http.Server{
		Addr:              cfg.HTTP.Addr,
		Handler:           httpRouter,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", cfg.HTTP.Addr, "version", version, "environment", cfg.Environment)
		err := server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serverErr <- err
	}()

	select {
	case err := <-serverErr:
		if err != nil {
			return fmt.Errorf("serve http: %w", err)
		}
		return nil
	case <-appCtx.Done():
		logger.Info("shutdown requested")
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancelShutdown()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	if err := <-serverErr; err != nil {
		return fmt.Errorf("serve http during shutdown: %w", err)
	}
	logger.Info("http server stopped")
	return nil
}

// newModelClient 根据模型配置创建实际客户端。
// fake 仅用于显式的开发或测试配置；默认部署模板使用 deepseek。
func newModelClient(cfg config.LLM) (llm.Client, error) {
	switch cfg.Provider {
	case config.LLMProviderDeepSeek:
		client, err := deepseek.NewClient(deepseek.Config{
			BaseURL:          cfg.BaseURL,
			APIKey:           cfg.APIKey,
			DefaultModel:     cfg.Model,
			RequestTimeout:   cfg.RequestTimeout,
			MaxResponseBytes: cfg.MaxResponseBytes,
		})
		if err != nil {
			return nil, fmt.Errorf("create DeepSeek model client: %w", err)
		}
		return client, nil
	case config.LLMProviderFake:
		return fake.New(), nil
	default:
		return nil, fmt.Errorf("unsupported model provider %q", cfg.Provider)
	}
}

func newLogger(cfg config.Config) *slog.Logger {
	level := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	options := &slog.HandlerOptions{Level: level}
	if cfg.Environment == "production" {
		return slog.New(slog.NewJSONHandler(os.Stdout, options))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, options))
}
