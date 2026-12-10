package fiber

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Version is set by the linker for release and container builds.
var Version = "dev"

func NewHandler(config Config, token string) (http.Handler, error) {
	if !bearer.MatchString(token) {
		return nil, errors.New("set FIBER_MCP_TOKEN or use --token-file with a valid Bearer token")
	}
	registry := prometheus.NewRegistry()
	diagnostics := newDiagnostics(config, registry)
	server := mcp.NewServer(&mcp.Implementation{Name: "fiber-mcp", Version: Version}, &mcp.ServerOptions{
		Instructions: "Call list_nodes to find a configured node. Specify its name in every diagnostic query.",
	})
	diagnostics.register(server)
	stream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		MaxRequestBodyBytes:          64 << 10,
		PropagateRequestCancellation: true,
	})

	mux := http.NewServeMux()
	mcpHandler := authorize(token, http.NewCrossOriginProtection().Handler(stream))
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		defer func() {
			log.Printf("MCP request method=%q path=/mcp remote=%q duration=%s",
				r.Method, r.RemoteAddr, time.Since(start).Round(time.Microsecond))
		}()
		mcpHandler.ServeHTTP(w, r)
	})
	mux.Handle("GET /metrics", authorize(token, promhttp.HandlerFor(registry, promhttp.HandlerOpts{})))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	return mux, nil
}

func authorize(token string, handler http.Handler) http.Handler {
	expected := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		provided := sha256.Sum256([]byte(value))
		if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(provided[:], expected[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="fiber-mcp"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	})
}
