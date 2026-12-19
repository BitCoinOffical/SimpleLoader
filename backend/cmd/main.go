package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/BitCoinOffical/SimpleLoader/config"
	"github.com/BitCoinOffical/SimpleLoader/internal/api"
	"github.com/BitCoinOffical/SimpleLoader/internal/api/handlers"
	"github.com/BitCoinOffical/SimpleLoader/internal/api/middleware"
	"github.com/BitCoinOffical/SimpleLoader/internal/api/validators"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func main() {
	if err := run(); err != nil {
		log.Printf("SimpleLoader stopped: %v", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.NewLoad()
	if err != nil {
		return err
	}

	logger, err := newLogger(string(cfg.App.Environment), cfg.App.DebugLevel)
	if err != nil {
		return err
	}
	defer func() { _ = logger.Sync() }()

	logger.Info("configuration loaded",
		zap.String("environment", string(cfg.App.Environment)),
		zap.Int("port", cfg.App.Port),
		zap.String("log_level", cfg.App.DebugLevel),
	)

	validation, ok := binding.Validator.Engine().(*validator.Validate)
	if !ok {
		return errors.New("Gin validator is unavailable")
	}
	if err := validation.RegisterValidation("video_url", validators.ValidatorURL); err != nil {
		return err
	}
	if err := validation.RegisterValidation("password", validators.ValidatorPassword); err != nil {
		return err
	}

	h, err := handlers.NewHandlers(logger, cfg.Egress.ProxyURL)
	if err != nil {
		return err
	}

	limiterConfig := middleware.ClientLimiterConfig{
		RequestsPerMinute:   cfg.RateLimit.RequestsPerMinute,
		Burst:               cfg.RateLimit.Burst,
		MaxConcurrentPerIP:  cfg.RateLimit.MaxConcurrentPerIP,
		MaxConcurrentGlobal: cfg.RateLimit.MaxConcurrentGlobal,
		MaxTrackedClients:   cfg.RateLimit.MaxTrackedClients,
		ClientTTL:           cfg.RateLimit.ClientTTL,
	}

	server, err := api.NewServer(h, api.ServerConfig{
		Address:         cfg.App.Address(),
		TrustedProxies:  cfg.App.TrustedProxies,
		ShutdownTimeout: cfg.App.ShutdownTimeout,
		Limiter:         limiterConfig,
	}, logger)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return server.Run(ctx)
}

func newLogger(environment, debugLevel string) (*zap.Logger, error) {
	var loggerConfig zap.Config
	if environment == string(config.EnvDev) {
		loggerConfig = zap.NewDevelopmentConfig()
	} else {
		loggerConfig = zap.NewProductionConfig()
	}

	var level zapcore.Level
	if environment == string(config.EnvDev) {
		// Development mode is intentionally verbose; DEBUG_LEVEL cannot
		// accidentally hide diagnostic events while APP_ENV=dev.
		level = zap.DebugLevel
	} else if err := level.UnmarshalText([]byte(debugLevel)); err != nil {
		return nil, err
	}
	loggerConfig.Level = zap.NewAtomicLevelAt(level)
	loggerConfig.OutputPaths = []string{"stdout"}
	loggerConfig.ErrorOutputPaths = []string{"stderr"}

	return loggerConfig.Build()
}
