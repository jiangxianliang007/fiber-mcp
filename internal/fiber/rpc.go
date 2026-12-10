package fiber

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
)

type method string

const (
	nodeInfo       method = "node_info"
	listPeers      method = "list_peers"
	listChannels   method = "list_channels"
	graphNodes     method = "graph_nodes"
	graphChannels  method = "graph_channels"
	getPayment     method = "get_payment"
	listPayments   method = "list_payments"
	getInvoice     method = "get_invoice"
	maxRPCResponse        = 1 << 20
)

type rpcClient struct {
	config Config
	client *http.Client
	id     atomic.Uint64
}

type rpcResult struct {
	Node   NodeInfo                   `json:"node"`
	Result map[string]json.RawMessage `json:"result"`
}

type rpcRequest struct {
	Version string `json:"jsonrpc"`
	ID      string `json:"id"`
	Method  method `json:"method"`
	Params  []any  `json:"params"`
}

type rpcResponse struct {
	Version string                     `json:"jsonrpc"`
	ID      string                     `json:"id"`
	Result  map[string]json.RawMessage `json:"result"`
	Error   *struct {
		Code *int `json:"code"`
	} `json:"error"`
}

func newRPCClient(config Config) *rpcClient {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &rpcClient{
		config: config,
		client: &http.Client{
			Transport: transport,
			Timeout:   config.RPCTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (client *rpcClient) call(ctx context.Context, name string, rpcMethod method, params any) (rpcResult, error) {
	switch rpcMethod {
	case nodeInfo, listPeers, listChannels, graphNodes, graphChannels, getPayment, listPayments, getInvoice:
	default:
		return rpcResult{}, errors.New("RPC method is outside the read-only allowlist")
	}
	index, ok := client.config.names[name]
	if !ok {
		return rpcResult{}, errors.New("Unknown Fiber node. Call list_nodes to see configured nodes.")
	}
	entry := client.config.Nodes[index]
	label := entry.Name + "/" + string(rpcMethod)
	request := rpcRequest{Version: "2.0", ID: strconv.FormatUint(client.id.Add(1), 10), Method: rpcMethod, Params: []any{}}
	if params != nil {
		request.Params = []any{params}
	}
	body, err := json.Marshal(request)
	if err != nil {
		return rpcResult{}, fmt.Errorf("%s: cannot encode RPC request", label)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, entry.RPCURL, bytes.NewReader(body))
	if err != nil {
		return rpcResult{}, fmt.Errorf("%s: cannot build RPC request", label)
	}
	req.Header.Set("Content-Type", "application/json")
	if entry.token != "" {
		req.Header.Set("Authorization", "Bearer "+entry.token)
	}
	resp, err := client.client.Do(req)
	if err != nil {
		return rpcResult{}, upstreamFailure(label, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return rpcResult{}, fmt.Errorf("%s: upstream authorization failed (HTTP %d)", label, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return rpcResult{}, fmt.Errorf("%s: upstream HTTP %d", label, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRPCResponse+1))
	if err != nil {
		return rpcResult{}, upstreamFailure(label, err)
	}
	if len(data) > maxRPCResponse {
		return rpcResult{}, fmt.Errorf("%s: upstream response exceeded 1 MiB", label)
	}
	var reply rpcResponse
	if err := json.Unmarshal(data, &reply); err != nil || reply.Version != "2.0" || reply.ID != request.ID {
		return rpcResult{}, fmt.Errorf("%s: invalid upstream JSON-RPC response", label)
	}
	if reply.Error != nil && reply.Error.Code != nil && reply.Result == nil {
		description := "RPC error"
		switch *reply.Error.Code {
		case -32999:
			description = "upstream authorization failed"
		case -32601:
			description = "method unavailable"
		case -32602:
			description = "invalid parameters"
		case -32603:
			description = "internal error"
		}
		return rpcResult{}, fmt.Errorf("%s: %s (%d)", label, description, *reply.Error.Code)
	}
	if reply.Error != nil || reply.Result == nil {
		return rpcResult{}, fmt.Errorf("%s: expected an object in the upstream result", label)
	}
	return rpcResult{Node: entry.NodeInfo, Result: reply.Result}, nil
}

func upstreamFailure(label string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: upstream timed out", label)
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return fmt.Errorf("%s: upstream timed out", label)
	}
	return fmt.Errorf("%s: upstream connection or response failed", label)
}
