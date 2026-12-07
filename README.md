# Fiber MCP

用于 Nervos Fiber 节点排障的只读 MCP 服务。使用 Go 和官方 MCP Go SDK，提供 Streamable HTTP。可与 `fiber-rpc-proxy` 并行部署验证。业务请求继续走原生 Fiber RPC。

## 节点配置

```bash
cp config.example.yaml config.yaml
```

把示例地址换成实际的 Fiber RPC 地址，删除未使用的示例节点。

```yaml
listen: "127.0.0.1:8765"
rpc_timeout: 5s
nodes:
  - name: mainnet-public-1
    network: mainnet
    role: public
    aliases: [fiber-mainnet-1]
    rpc_url: https://fiber-mainnet-1.example.com/rpc
    token_env: FIBER_MAINNET_PUBLIC_1_TOKEN
```

`name` 是规范名称，建议与 Grafana、Loki 和 Prometheus 的节点标识统一。`aliases` 可选，全部名称和别名必须唯一。每条配置应指向一台确定的 Fiber 节点。如果节点共享反向代理域名，请给每台节点配置独立的上游路径。

通过环境变量 `FIBER_MCP_TOKEN` 设置 MCP 入口的 Bearer token。启用了 Biscuit 的上游从对应的 `token_env` 读取 token，并用 `Authorization: Bearer` 调用上游 RPC。按实际使用的工具配置 Fiber 的 `node`、`peers`、`channels`、`graph`、`payments` 和 `invoices` 只读权限。

## 启动

使用 Go 1.25 或更新版本编译。为 MCP 进程注入入口 token 和配置引用的上游 token，然后启动。

```bash
go build -o fiber-mcp ./cmd/fiber-mcp
./fiber-mcp -config config.yaml
```

Docker Compose 部署时，复制 `.env.example` 为 `.env` 并填写 token。可用 `openssl rand -hex 32` 生成入口 token。

```bash
cp .env.example .env
docker compose up -d --build
```

Compose 将宿主机入口绑定到 `127.0.0.1:8765`。容器里的 `127.0.0.1` 指向容器自身。使用其他容器名、内网 DNS 或内网地址连接 Fiber RPC。跨主机传输 token 时使用 HTTPS。远程访问 MCP 时，可通过 SSH 本地转发，或由内网 HTTPS 反向代理转发。

## MCP 客户端

将客户端的传输方式设为 **Streamable HTTP**，URL 设为 `http://127.0.0.1:8765/mcp`，并通过请求头 `Authorization: Bearer <FIBER_MCP_TOKEN>` 传入 token。

先调用 `list_nodes` 查找节点，再调用 `node_info({"node":"mainnet-public-1"})`。上游查询结果中的 `node` 返回规范名称、网络和角色，便于与日志对照。节点发现仅返回运维标识。

| 工具 | 用途 |
| --- | --- |
| `list_nodes` | 查看配置的节点和别名 |
| `node_info` | 检查 RPC 响应，查看版本、公钥和特性 |
| `list_peers` | 查看已连接的对端 |
| `list_channels` | 查看本地通道，支持对端公钥及待开通、已关闭状态筛选 |
| `graph_nodes` / `graph_channels` | 分页查看公共网络图 |
| `get_payment` / `list_payments` | 查看本地支付状态、路由和失败信息 |
| `get_invoice` | 按支付哈希查看发票状态、币种和金额 |

分页工具的 `limit` 范围是 1–100，默认为 15。使用同一节点和查询条件，将 `last_cursor` 传给下一次调用的 `after`。空列表表示没有更多记录。支付结果省略 preimage 和自定义记录。上游响应限制为 1 MiB，超过时可缩小分页大小或按对端公钥筛选通道。

RPC 定义参考 [Fiber v0.9.1](https://github.com/nervosnetwork/fiber/blob/v0.9.1/crates/fiber-lib/src/rpc/README.md) 和 [Fiber v0.11.0-rc2](https://github.com/nervosnetwork/fiber/blob/v0.11.0-rc2/crates/fiber-lib/src/rpc/README.md)。

## 健康检查和 Prometheus

`GET /healthz` 返回 204，表示 MCP 进程正在提供 HTTP 服务。排查实际 Fiber 节点时，按节点调用 `node_info`。

`GET /metrics` 使用和 MCP 入口相同的 Bearer token。镜像部署时可以在 Prometheus 主机上使用凭证文件。

```yaml
scrape_configs:
  - job_name: fiber-mcp
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/secrets/fiber-mcp-token
    static_configs:
      - targets: ["127.0.0.1:8765"]
```

`fiber_mcp_rpc_requests_total` 按节点、RPC 方法和结果计数。 `fiber_mcp_rpc_duration_seconds` 记录耗时。按 Prometheus 所在网络换成实际的可达目标地址。

## 测试

```bash
go test ./...
```
