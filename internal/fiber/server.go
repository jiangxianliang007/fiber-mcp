package fiber

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func NewHandler(config Config, token string) (http.Handler, error) {
	if !bearer.MatchString(token) {
		return nil, errors.New("set FIBER_MCP_TOKEN to a valid Bearer token")
	}
	registry := prometheus.NewRegistry()
	diagnostics := newDiagnostics(config, registry)
	server := mcp.NewServer(&mcp.Implementation{Name: "fiber-mcp", Version: "0.1.0"}, &mcp.ServerOptions{
		Instructions: "Call list_nodes to find a configured node. Specify its name or alias in every diagnostic query.",
	})
	diagnostics.register(server)
	stream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		MaxRequestBodyBytes:          64 << 10,
		PropagateRequestCancellation: true,
	})

	mux := http.NewServeMux()
	mux.Handle("/mcp", authorize(token, http.NewCrossOriginProtection().Handler(stream)))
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
