package main

import (
	"log"

	"github.com/BitCoinOffical/SimpleLoader/internal/api"
	"github.com/BitCoinOffical/SimpleLoader/internal/api/handlers"
	"go.uber.org/zap"
)

func main() {
	logger, err := zap.NewDevelopment()
	log.Println(err)
	h := handlers.NewHandlers(logger)
	server := api.NewServer(h)
	err = server.Run()
	log.Println(err)
}
