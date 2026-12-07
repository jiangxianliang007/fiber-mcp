package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jiangxianliang007/fiber-mcp/internal/fiber"
)

func main() {
	configPath := flag.String("config", "config.yaml", "Path to the YAML config file")
	listen := flag.String("listen", "", "Override the listen address in YAML")
	flag.Parse()

	config, err := fiber.ReadConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	if *listen != "" {
		config.Listen = *listen
	}
	handler, err := fiber.NewHandler(config, os.Getenv("FIBER_MCP_TOKEN"))
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{
		Addr:              config.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      config.RPCTimeout + 10*time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		log.Printf("Fiber MCP listening on %s", config.Listen)
		serveErr <- server.ListenAndServe()
	}()
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			log.Fatal(err)
		}
	}
}
