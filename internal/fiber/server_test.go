package fiber

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	mcpToken      = "test-mcp-token"
	upstreamToken = "test-upstream-token"
)

type authorizedTransport struct {
	base  http.RoundTripper
	token string
}

func (transport authorizedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.Header.Set("Authorization", "Bearer "+transport.token)
	return transport.base.RoundTrip(copy)
}

func testConfig(t *testing.T, upstream string) Config {
	t.Helper()
	config, err := LoadConfig(strings.NewReader(fmt.Sprintf(`
nodes:
  - name: mainnet-public-1
    network: mainnet
    role: public
    aliases: [fiber-mainnet-1]
    rpc_url: %s/main
    token_env: FIBER_TEST_UPSTREAM_TOKEN
  - name: testnet-bootnode-1
    rpc_url: %s/test
  - name: redirect
    rpc_url: %s/redirect
  - name: unavailable
    rpc_url: %s/unavailable
`, upstream, upstream, upstream, upstream)), func(string) string { return upstreamToken })
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func TestStreamableHTTPDiagnostics(t *testing.T) {
	type request struct {
		Path, Auth string
		rpcRequest
	}
	calls := make(chan request, 20)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		call := request{Path: req.URL.Path, Auth: req.Header.Get("Authorization")}
		if err := json.NewDecoder(req.Body).Decode(&call.rpcRequest); err != nil {
			http.Error(w, "bad test request", http.StatusBadRequest)
			return
		}
		calls <- call
		if call.Path == "/redirect" {
			http.Redirect(w, req, "/main", http.StatusTemporaryRedirect)
			return
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": call.ID}
		if call.Path == "/unavailable" {
			reply["error"] = map[string]any{"code": -32601, "message": "private-upstream-message"}
		} else {
			switch call.Method {
			case getPayment:
				reply["result"] = map[string]any{"status": "Failed", "payment_preimage": "private-preimage"}
			case listPayments:
				reply["result"] = map[string]any{"payments": []map[string]any{
					{"status": "Failed", "custom_records": "private-custom-records"},
				}, "last_cursor": nil}
			case getInvoice:
				reply["result"] = map[string]any{"status": "Open", "invoice": map[string]string{
					"currency": "Fibb", "amount": "0x2a", "signature": "private-signature",
				}, "invoice_address": "private-invoice"}
			default:
				reply["result"] = map[string]string{"version": "mock"}
			}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer upstream.Close()

	config := testConfig(t, upstream.URL)
	handler, err := NewHandler(config, mcpToken)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	httpClient := server.Client()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, route := range []string{"/mcp", "/metrics", "/healthz"} {
		resp, err := httpClient.Get(server.URL + route)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		want := http.StatusUnauthorized
		if route == "/healthz" {
			want = http.StatusNoContent
		}
		if resp.StatusCode != want {
			t.Fatalf("%s status = %d, want %d", route, resp.StatusCode, want)
		}
	}

	authed := &http.Client{Transport: authorizedTransport{base: httpClient.Transport, token: mcpToken}}
	transport := &mcp.StreamableClientTransport{
		Endpoint: server.URL + "/mcp", HTTPClient: authed, DisableStandaloneSSE: true,
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "integration-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	listing, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Tools) != 10 {
		t.Fatalf("expected 10 tools, got %d", len(listing.Tools))
	}
	for _, tool := range listing.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Fatalf("%s is missing the read-only annotation", tool.Name)
		}
	}

	call := func(tool string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	output := func(result *mcp.CallToolResult) string {
		t.Helper()
		if result.IsError {
			t.Fatalf("unexpected tool error: %s", result.Content[0].(*mcp.TextContent).Text)
		}
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	discovery := output(call("list_nodes", nil))
	if discovery != `{"nodes":[{"name":"mainnet-public-1"},{"name":"testnet-bootnode-1"},{"name":"redirect"},{"name":"unavailable"}]}` {
		t.Fatalf("unexpected discovery result %s", discovery)
	}

	hash := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		method         method
		args           map[string]any
		path, auth     string
		params         []any
		want, redacted string
	}{
		{nodeInfo, map[string]any{"node": "fiber-mainnet-1"}, "/main", "Bearer " + upstreamToken, []any{}, "mainnet-public-1", upstreamToken},
		{listPeers, map[string]any{"node": "testnet-bootnode-1"}, "/test", "", []any{}, "mock", upstreamToken},
		{listChannels, map[string]any{"node": "testnet-bootnode-1", "only_pending": true}, "/test", "", []any{
			map[string]any{"include_closed": false, "only_pending": true},
		}, "mock", upstreamToken},
		{graphChannels, map[string]any{"node": "testnet-bootnode-1", "limit": 16, "after": "0x01"}, "/test", "", []any{
			map[string]any{"limit": "0x10", "after": "0x01"},
		}, "mock", upstreamToken},
		{getPayment, map[string]any{"node": "mainnet-public-1", "payment_hash": hash}, "/main", "Bearer " + upstreamToken, []any{
			map[string]any{"payment_hash": "0x" + hash},
		}, "Failed", "private-preimage"},
		{listPayments, map[string]any{"node": "testnet-bootnode-1", "status": "Failed"}, "/test", "", []any{
			map[string]any{"limit": "0xf", "status": "Failed"},
		}, "Failed", "private-custom-records"},
		{getInvoice, map[string]any{"node": "testnet-bootnode-1", "payment_hash": hash}, "/test", "", []any{
			map[string]any{"payment_hash": "0x" + hash},
		}, "0x2a", "private-signature"},
	} {
		got := output(call(string(tc.method), tc.args))
		if !strings.Contains(got, tc.want) || strings.Contains(got, tc.redacted) {
			t.Fatalf("%s returned %s", tc.method, got)
		}
		name := tc.args["node"].(string)
		if name == "fiber-mainnet-1" {
			name = "mainnet-public-1"
		}
		if !strings.Contains(got, fmt.Sprintf(`"node":{"name":%q}`, name)) {
			t.Fatalf("%s returned unexpected node metadata: %s", tc.method, got)
		}
		select {
		case req := <-calls:
			if req.Method != tc.method || req.Path != tc.path || req.Auth != tc.auth || !reflect.DeepEqual(req.Params, tc.params) {
				t.Fatalf("%s sent an unexpected upstream request", tc.method)
			}
		default:
			t.Fatalf("%s made no upstream request", tc.method)
		}
	}
	for tool, args := range map[string]map[string]any{
		"node_info":     {"node": "http://unconfigured.example"},
		"graph_nodes":   {"node": "mainnet-public-1", "limit": 101},
		"list_channels": {"node": "mainnet-public-1", "include_closed": true, "only_pending": true},
	} {
		if !call(tool, args).IsError {
			t.Fatalf("%s accepted invalid arguments", tool)
		}
	}
	diagnostics := newDiagnostics(config, prometheus.NewRegistry())
	diagnostics.register(mcp.NewServer(&mcp.Implementation{Name: "test"}, nil))
	if _, err := diagnostics.rpc.call(ctx, "mainnet-public-1", "send_payment", nil); err == nil {
		t.Fatal("RPC allowlist accepted a write method")
	}
	if len(calls) != 0 {
		t.Fatal("invalid calls reached upstream")
	}

	for alias, want := range map[string]string{"redirect": "HTTP 307", "unavailable": "method unavailable (-32601)"} {
		result := call("node_info", map[string]any{"node": alias})
		if !result.IsError {
			t.Fatalf("%s unexpectedly succeeded", alias)
		}
		message := result.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(message, want) || strings.Contains(message, "private-upstream-message") {
			t.Fatalf("unexpected tool error: %s", message)
		}
		if req := <-calls; req.Path != "/"+alias || len(calls) != 0 {
			t.Fatalf("%s made an unexpected upstream request", alias)
		}
	}

	resp, err := authed.Get(server.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	metrics, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK ||
		!strings.Contains(string(metrics), `fiber_mcp_rpc_requests_total{method="node_info",node="mainnet-public-1",outcome="success"} 1`) ||
		strings.Contains(string(metrics), upstreamToken) {
		t.Fatalf("unexpected scrape result: %d", resp.StatusCode)
	}

	var checks nodeChecks
	if err := json.Unmarshal([]byte(output(call("check_nodes", nil))), &checks); err != nil {
		t.Fatal(err)
	}
	if checks.Total != 4 || checks.Reachable != 2 || checks.Failed != 2 || checks.NotChecked != 0 {
		t.Fatalf("unexpected node counts: %+v", checks)
	}
	for i, name := range []string{"mainnet-public-1", "testnet-bootnode-1", "redirect", "unavailable"} {
		got := checks.Nodes[i]
		if got.Name != name || got.DurationMS == nil {
			t.Fatalf("unexpected check result: %+v", got)
		}
		if i < 2 && (got.Status != "ok" || got.Version != "mock") {
			t.Fatalf("unexpected successful result: %+v", got)
		}
		if i >= 2 && (got.Status != "error" || got.Error == "" || strings.Contains(got.Error, "private-upstream-message")) {
			t.Fatalf("unexpected failed result: %+v", got)
		}
	}
}

func TestRejectsInvalidCredentialsAndDuplicateAliases(t *testing.T) {
	if _, err := NewHandler(Config{}, ""); err == nil {
		t.Fatal("HTTP handler accepted an empty token")
	}
	config := `
nodes:
  - name: one
    network: mainnet
    aliases: [duplicate]
    rpc_url: http://127.0.0.1:8227
    token_env: FIBER_ONE_TOKEN
  - name: duplicate
    rpc_url: http://127.0.0.1:9227
`
	for _, tc := range []struct{ token, want string }{
		{"", "set FIBER_ONE_TOKEN"},
		{"valid", "duplicate node name or alias"},
	} {
		_, err := LoadConfig(strings.NewReader(config), func(string) string { return tc.token })
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("error = %v, want %q", err, tc.want)
		}
	}
}

func TestFiberRPCAuthorizationRejection(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var call rpcRequest
		if err := json.NewDecoder(request.Body).Decode(&call); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      call.ID,
			"error":   map[string]any{"code": -32999, "message": "private-upstream-message"},
		})
	}))
	defer upstream.Close()

	diagnostics := newDiagnostics(testConfig(t, upstream.URL), prometheus.NewRegistry())
	diagnostics.register(mcp.NewServer(&mcp.Implementation{Name: "test"}, nil))
	rpc := diagnostics.rpc
	_, err := rpc.call(context.Background(), "mainnet-public-1", listChannels, map[string]any{})
	const want = "mainnet-public-1/list_channels: upstream authorization failed (-32999)"
	if err == nil || err.Error() != want {
		t.Fatalf("RPC error = %v, want %q", err, want)
	}
}
