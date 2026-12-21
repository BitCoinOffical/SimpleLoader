package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/security/egressproxy"
	"github.com/BitCoinOffical/SimpleLoader/internal/security/network"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		client := &http.Client{Timeout: 2 * time.Second}
		response, err := client.Get("http://172.31.0.2:3128/healthz")
		if err != nil {
			os.Exit(1)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			os.Exit(1)
		}
		return
	}

	// EGRESS_LOG_LEVEL=debug adds one line per CONNECT request and per
	// closed tunnel (host, byte counters, why each side ended).
	var level zapcore.Level
	if raw := os.Getenv("EGRESS_LOG_LEVEL"); raw != "" {
		if err := level.UnmarshalText([]byte(raw)); err != nil {
			log.Fatal("EGRESS_LOG_LEVEL must be debug, info, warn, or error")
		}
	}
	loggerConfig := zap.NewProductionConfig()
	loggerConfig.Level = zap.NewAtomicLevelAt(level)
	logger, err := loggerConfig.Build()
	if err != nil {
		log.Fatal("failed to initialize logger")
	}
	defer logger.Sync()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	resolver, err := network.EgressResolver(os.Getenv("EGRESS_DNS_FALLBACK"))
	if err != nil {
		logger.Fatal("Invalid DNS configuration", zap.Error(err))
	}
	proxy, err := egressproxy.StartOnWithLogger(ctx, resolver, "172.31.0.2:3128", logger)
	if err != nil {
		logger.Fatal("failed to start egress proxy", zap.Error(err))
	}

	logger.Info("restricted egress proxy started")
	<-ctx.Done()
	if err := proxy.Close(); err != nil {
		logger.Error("failed to stop egress proxy", zap.Error(err))
	}
}
