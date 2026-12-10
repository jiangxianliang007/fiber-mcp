package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jiangxianliang007/fiber-mcp/internal/fiber"
	"github.com/joho/godotenv"
)

func main() {
	configPath := flag.String("config", "config.yaml", "Path to the YAML config file")
	listen := flag.String("listen", "", "Override the listen address in YAML")
	tokenFile := flag.String("token-file", "", "Read the MCP Bearer token from a file instead of FIBER_MCP_TOKEN")
	showVersion := flag.Bool("version", false, "Print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("fiber-mcp %s\n", fiber.Version)
		return
	}

	envPath := filepath.Join(filepath.Dir(*configPath), ".env")
	if err := godotenv.Load(envPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatalf("cannot load %q: check file permissions and dotenv syntax", envPath)
	}

	config, err := fiber.ReadConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	if *listen != "" {
		config.Listen = *listen
	}
	token := os.Getenv("FIBER_MCP_TOKEN")
	if *tokenFile != "" {
		contents, err := os.ReadFile(*tokenFile)
		if err != nil {
			log.Fatalf("read MCP token file: %v", err)
		}
		token = strings.TrimSpace(string(contents))
	}
	handler, err := fiber.NewHandler(config, token)
	if err != nil {
		log.Fatal(err)
	}
	// Log node names only. Upstream addresses and credentials stay in the configuration.
	nodeNames := make([]string, 0, len(config.Nodes))
	for _, node := range config.Nodes {
		nodeNames = append(nodeNames, node.Name)
	}
	log.Printf("Fiber MCP configuration loaded: node_count=%d nodes=%q rpc_timeout=%s", len(nodeNames), nodeNames, config.RPCTimeout)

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
		log.Printf("Fiber MCP listening on %s (version=%s)", config.Listen, fiber.Version)
		serveErr <- server.ListenAndServe()
	}()
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	case <-ctx.Done():
		log.Print("Fiber MCP shutting down")
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			log.Fatal(err)
		}
	}
}
