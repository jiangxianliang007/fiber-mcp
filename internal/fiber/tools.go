package fiber

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
)

var (
	hashPattern   = regexp.MustCompile(`^(0x)?[0-9a-fA-F]{64}$`)
	pubkeyPattern = regexp.MustCompile(`^(0x)?0[23][0-9a-fA-F]{64}$`)
	cursorPattern = regexp.MustCompile(`^0x([0-9a-fA-F]{2})*$`)
)

type nodeArgs struct {
	Node string `json:"node" jsonschema:"Configured node name from list_nodes"`
}

type channelArgs struct {
	nodeArgs
	Pubkey        string `json:"pubkey,omitempty" jsonschema:"Compressed peer pubkey in hex"`
	IncludeClosed bool   `json:"include_closed,omitempty" jsonschema:"Include closed channels"`
	OnlyPending   bool   `json:"only_pending,omitempty" jsonschema:"Only return pending channels"`
}

type pageArgs struct {
	nodeArgs
	Limit *int   `json:"limit,omitempty" jsonschema:"Page size from 1 to 100 (default 15)"`
	After string `json:"after,omitempty" jsonschema:"Cursor from the previous page"`
}

type paymentsArgs struct {
	pageArgs
	Status string `json:"status,omitempty" jsonschema:"Created, Inflight, Success, or Failed"`
}

type hashArgs struct {
	nodeArgs
	PaymentHash string `json:"payment_hash" jsonschema:"32-byte payment hash in hex"`
}

type diagnostics struct {
	rpc      *rpcClient
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

func newDiagnostics(config Config, registry *prometheus.Registry) *diagnostics {
	requests := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fiber_mcp_rpc_requests_total",
		Help: "Completed Fiber RPC requests by node, method, and outcome.",
	}, []string{"node", "method", "outcome"})
	duration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "fiber_mcp_rpc_duration_seconds",
		Help: "Duration of Fiber RPC requests by node and method.",
	}, []string{"node", "method"})
	registry.MustRegister(requests, duration)
	return &diagnostics{rpc: newRPCClient(config), requests: requests, duration: duration}
}

func (d *diagnostics) call(ctx context.Context, name string, rpcMethod method, params any) (rpcResult, error) {
	start := time.Now()
	result, err := d.rpc.call(ctx, name, rpcMethod, params)
	if index, found := d.rpc.config.names[name]; found {
		node := d.rpc.config.Nodes[index].Name
		elapsed := time.Since(start)
		outcome := "success"
		if err != nil {
			outcome = "error"
			log.Printf("Fiber RPC node=%q method=%s outcome=%s duration=%s error=%q",
				node, rpcMethod, outcome, elapsed.Round(time.Microsecond), err)
		} else {
			log.Printf("Fiber RPC node=%q method=%s outcome=%s duration=%s",
				node, rpcMethod, outcome, elapsed.Round(time.Microsecond))
		}
		d.requests.WithLabelValues(node, string(rpcMethod), outcome).Inc()
		d.duration.WithLabelValues(node, string(rpcMethod)).Observe(elapsed.Seconds())
	}
	return result, err
}

func addTool[In, Out any](
	server *mcp.Server, name, description string, handle func(context.Context, In) (Out, error),
) {
	closed := false
	mcp.AddTool(server, &mcp.Tool{
		Name: name, Description: description,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closed},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args In) (*mcp.CallToolResult, any, error) {
		result, err := handle(ctx, args)
		return nil, result, err
	})
}

// registerRPC defines both the MCP tool and the corresponding read-only RPC permission.
func registerRPC[In, Out any](d *diagnostics, server *mcp.Server, method method, description string,
	handle func(context.Context, In) (Out, error),
) {
	addTool(server, string(method), description, handle)
	d.rpc.allowed[method] = struct{}{}
}

func (d *diagnostics) register(server *mcp.Server) {
	type nodeList struct {
		Nodes []NodeInfo `json:"nodes"`
	}
	addTool(server, "list_nodes", "List the names of configured Fiber nodes.", func(_ context.Context, _ struct{}) (nodeList, error) {
		result := nodeList{Nodes: make([]NodeInfo, 0, len(d.rpc.config.Nodes))}
		for _, node := range d.rpc.config.Nodes {
			result.Nodes = append(result.Nodes, node.NodeInfo)
		}
		return result, nil
	})
	addTool(server, "check_nodes", "Check node_info across all configured Fiber nodes. Reports RPC status, latency and version per node.", d.checkNodes)
	registerRPC(d, server, nodeInfo, "Check the selected node RPC and read its version, public key, and features.", func(ctx context.Context, args nodeArgs) (rpcResult, error) {
		return d.call(ctx, args.Node, nodeInfo, nil)
	})
	registerRPC(d, server, listPeers, "List connected peers on the selected node.", func(ctx context.Context, args nodeArgs) (rpcResult, error) {
		return d.call(ctx, args.Node, listPeers, nil)
	})
	registerRPC(d, server, listChannels, "Read local channel state, with optional peer and state filters.", d.channels)
	registerRPC(d, server, graphNodes, "Page through public nodes in the selected node's graph. Pass last_cursor as after.", d.graph(graphNodes))
	registerRPC(d, server, graphChannels, "Page through public channels in the selected node's graph. Pass last_cursor as after.", d.graph(graphChannels))
	registerRPC(d, server, getPayment, "Look up a local payment's status, route, and failure details by payment hash.", d.payment)
	registerRPC(d, server, listPayments, "Page through local payments, optionally filtered by status. Pass last_cursor as after.", d.payments)
	registerRPC(d, server, getInvoice, "Read local invoice status, currency, and amount by payment hash.", d.invoice)
}

type nodeCheck struct {
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	DurationMS *float64 `json:"duration_ms,omitempty"`
	Version    string   `json:"version,omitempty"`
	Error      string   `json:"error,omitempty"`
}

type nodeChecks struct {
	Nodes      []nodeCheck `json:"nodes"`
	Total      int         `json:"total"`
	Reachable  int         `json:"reachable"`
	Failed     int         `json:"failed"`
	NotChecked int         `json:"not_checked"`
}

func (d *diagnostics) checkNodes(ctx context.Context, _ struct{}) (nodeChecks, error) {
	nodes := d.rpc.config.Nodes
	checks := nodeChecks{Total: len(nodes), Nodes: make([]nodeCheck, len(nodes))}
	ctx, cancel := context.WithTimeout(ctx, d.rpc.config.RPCTimeout)
	defer cancel()

	workers := min(4, len(nodes))
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(func() {
			for i := worker; i < len(nodes); i += workers {
				check := nodeCheck{Name: nodes[i].Name}
				if ctx.Err() != nil {
					check.Status = "not_checked"
					check.Error = "batch deadline reached before this node was checked"
					checks.Nodes[i] = check
					continue
				}

				start := time.Now()
				result, err := d.call(ctx, check.Name, nodeInfo, nil)
				elapsed := float64(time.Since(start).Microseconds()) / 1000
				check.DurationMS = &elapsed
				if err != nil {
					check.Status = "error"
					check.Error = err.Error()
				} else {
					check.Status = "ok"
					if version, found := result.Result["version"]; found {
						_ = json.Unmarshal(version, &check.Version)
					}
				}
				checks.Nodes[i] = check
			}
		})
	}
	wg.Wait()

	for _, check := range checks.Nodes {
		switch check.Status {
		case "ok":
			checks.Reachable++
		case "error":
			checks.Failed++
		case "not_checked":
			checks.NotChecked++
		}
	}
	return checks, nil
}

func (d *diagnostics) channels(ctx context.Context, args channelArgs) (rpcResult, error) {
	if args.IncludeClosed && args.OnlyPending {
		return rpcResult{}, errors.New("include_closed and only_pending are mutually exclusive")
	}
	params := map[string]any{"include_closed": args.IncludeClosed, "only_pending": args.OnlyPending}
	if args.Pubkey != "" {
		if !pubkeyPattern.MatchString(args.Pubkey) {
			return rpcResult{}, errors.New("pubkey must be a 33-byte compressed public key in hex")
		}
		params["pubkey"] = strings.TrimPrefix(args.Pubkey, "0x")
	}
	return d.call(ctx, args.Node, listChannels, params)
}

func pageLimit(value *int) (string, error) {
	limit := 15
	if value != nil {
		limit = *value
	}
	if limit < 1 || limit > 100 {
		return "", errors.New("limit must be between 1 and 100")
	}
	return "0x" + strconv.FormatInt(int64(limit), 16), nil
}

func (d *diagnostics) graph(graphMethod method) func(context.Context, pageArgs) (rpcResult, error) {
	return func(ctx context.Context, args pageArgs) (rpcResult, error) {
		limit, err := pageLimit(args.Limit)
		if err != nil {
			return rpcResult{}, err
		}
		params := map[string]string{"limit": limit}
		if args.After != "" {
			if len(args.After) > 2048 || !cursorPattern.MatchString(args.After) {
				return rpcResult{}, errors.New("after must be a hex cursor returned by the graph query")
			}
			params["after"] = args.After
		}
		return d.call(ctx, args.Node, graphMethod, params)
	}
}

func paymentHash(value string) (string, error) {
	if !hashPattern.MatchString(value) {
		return "", errors.New("expected a 32-byte payment hash in hex")
	}
	return "0x" + strings.TrimPrefix(value, "0x"), nil
}

func redactPayment(payment map[string]json.RawMessage) {
	delete(payment, "payment_preimage")
	delete(payment, "custom_records")
}

func (d *diagnostics) payment(ctx context.Context, args hashArgs) (rpcResult, error) {
	hash, err := paymentHash(args.PaymentHash)
	if err != nil {
		return rpcResult{}, err
	}
	result, err := d.call(ctx, args.Node, getPayment, map[string]string{"payment_hash": hash})
	if err == nil {
		redactPayment(result.Result)
	}
	return result, err
}

func (d *diagnostics) payments(ctx context.Context, args paymentsArgs) (rpcResult, error) {
	limit, err := pageLimit(args.Limit)
	if err != nil {
		return rpcResult{}, err
	}
	params := map[string]string{"limit": limit}
	switch args.Status {
	case "":
	case "Created", "Inflight", "Success", "Failed":
		params["status"] = args.Status
	default:
		return rpcResult{}, errors.New("status must be Created, Inflight, Success, or Failed")
	}
	if args.After != "" {
		params["after"], err = paymentHash(args.After)
		if err != nil {
			return rpcResult{}, err
		}
	}
	result, err := d.call(ctx, args.Node, listPayments, params)
	if err != nil {
		return rpcResult{}, err
	}
	var payments []map[string]json.RawMessage
	if err := json.Unmarshal(result.Result["payments"], &payments); err != nil || payments == nil {
		return rpcResult{}, fmt.Errorf("%s/list_payments: invalid upstream payment list", result.Node.Name)
	}
	for _, payment := range payments {
		redactPayment(payment)
	}
	result.Result["payments"], err = json.Marshal(payments)
	return result, err
}

type invoiceSummary struct {
	Node   NodeInfo `json:"node"`
	Result struct {
		PaymentHash string          `json:"payment_hash"`
		Status      json.RawMessage `json:"status"`
		Currency    json.RawMessage `json:"currency"`
		Amount      json.RawMessage `json:"amount"`
	} `json:"result"`
}

func (d *diagnostics) invoice(ctx context.Context, args hashArgs) (invoiceSummary, error) {
	hash, err := paymentHash(args.PaymentHash)
	if err != nil {
		return invoiceSummary{}, err
	}
	result, err := d.call(ctx, args.Node, getInvoice, map[string]string{"payment_hash": hash})
	if err != nil {
		return invoiceSummary{}, err
	}
	var invoice map[string]json.RawMessage
	if err := json.Unmarshal(result.Result["invoice"], &invoice); err != nil || invoice == nil || result.Result["status"] == nil {
		return invoiceSummary{}, fmt.Errorf("%s/get_invoice: invalid upstream invoice", result.Node.Name)
	}
	summary := invoiceSummary{Node: result.Node}
	summary.Result.PaymentHash = hash
	summary.Result.Status = result.Result["status"]
	summary.Result.Currency = invoice["currency"]
	summary.Result.Amount = invoice["amount"]
	return summary, nil
}
