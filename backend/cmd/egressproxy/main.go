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

	logger, err := zap.NewProduction()
	if err != nil {
		log.Fatal("failed to initialize logger")
	}
	defer logger.Sync()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	proxy, err := egressproxy.StartOn(ctx, network.SystemResolver(), "172.31.0.2:3128")
	if err != nil {
		logger.Fatal("failed to start egress proxy", zap.Error(err))
	}

	logger.Info("restricted egress proxy started")
	<-ctx.Done()
	if err := proxy.Close(); err != nil {
		logger.Error("failed to stop egress proxy", zap.Error(err))
	}
}
