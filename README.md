# Fiber MCP

用于 Nervos Fiber 节点排障的只读 MCP 服务。使用 Go 和官方 MCP Go SDK，提供 Streamable HTTP。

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
    rpc_url: https://fiber-mainnet-1.example.com/rpc
    token_env: FIBER_MAINNET_PUBLIC_1_TOKEN
```

`name` 必须唯一，`rpc_url` 填写对应节点的 RPC 地址。启用 Biscuit 的节点添加 `token_env`。每条配置应指向一台确定的 Fiber 节点。如果节点共享反向代理域名，请给每台节点配置独立的上游路径。

通过环境变量 `FIBER_MCP_TOKEN` 设置 MCP 入口的 Bearer token。启用了 Biscuit 的上游从对应的 `token_env` 读取 token，并用 `Authorization: Bearer` 调用上游 RPC。按实际使用的工具配置 Fiber 的 `node`、`peers`、`channels`、`graph`、`payments` 和 `invoices` 只读权限。

## 启动

### Docker Compose

首次部署时，运行以下命令生成入口 token 并写入 `.env`。已有 `.env` 时保留原文件。

```bash
(
  umask 077
  set -C
  token=$(openssl rand -hex 32) &&
    printf 'FIBER_MCP_TOKEN=%s\n' "$token" > .env
)
```

如果配置了上游 Biscuit，将对应的环境变量加到 `.env`。节点的 `rpc_url` 填容器可访问的地址。

```bash
docker compose up -d --pull always
```

Compose 默认使用 `ghcr.io/jiangxianliang007/fiber-mcp:latest`。如需固定版本，在 `.env` 设置 `FIBER_MCP_IMAGE` 为带版本标签的完整镜像地址。

### 本机编译

推荐 Go 1.27.4，最低要求 Go 1.25。配置了上游 Biscuit 时，先导出对应的环境变量。

```bash
FIBER_MCP_TOKEN=$(openssl rand -hex 32) &&
  export FIBER_MCP_TOKEN &&
  go build -o fiber-mcp ./cmd/fiber-mcp &&
  ./fiber-mcp -config config.yaml
```

## MCP 客户端

将客户端的传输方式设为 **Streamable HTTP**，URL 设为 `http://127.0.0.1:8765/mcp`，并通过请求头 `Authorization: Bearer <FIBER_MCP_TOKEN>` 传入 token。

先调用 `list_nodes` 查找节点，再调用 `node_info({"node":"mainnet-public-1"})`。节点发现和查询结果里的节点信息仅包含 `name`。

| 工具 | 用途 |
| --- | --- |
| `list_nodes` | 查看已配置的节点名称 |
| `node_info` | 检查 RPC 响应，查看版本、公钥和特性 |
| `list_peers` | 查看已连接的对端 |
| `list_channels` | 查看本地通道，支持对端公钥及待开通、已关闭状态筛选 |
| `graph_nodes` / `graph_channels` | 分页查看公共网络图 |
| `get_payment` / `list_payments` | 查看本地支付状态、路由和失败信息 |
| `get_invoice` | 按支付哈希查看发票状态、币种和金额 |

分页工具的 `limit` 范围是 1–100，默认为 15。使用同一节点和查询条件，将 `last_cursor` 传给下一次调用的 `after`。空列表表示没有更多记录。支付结果省略 preimage 和自定义记录。上游响应限制为 1 MiB，超过时可缩小分页大小或按对端公钥筛选通道。

RPC 定义参考 [Fiber v0.11.0-rc2（预发布）](https://github.com/nervosnetwork/fiber/blob/v0.11.0-rc2/crates/fiber-lib/src/rpc/README.md)。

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

## 镜像发布

发布 GitHub Release 时，Actions 会检查 Go 源码、依赖文件、`Dockerfile` 和 `.dockerignore`。首次发布会构建镜像，之后只有这些构建输入变化才重新构建。README、Compose 和 Go 测试文件的单独变更会跳过镜像发布。

镜像支持 `linux/amd64` 和 `linux/arm64`。有构建时会推送 Release 版本标签，正式发布更新 `latest`，预发布更新 `prerelease`。无构建的 Release 继续使用上一版镜像。

首次推送到 GHCR 后，如需匿名拉取，在 GitHub Packages 中把镜像设为 Public。

## 测试

```bash
go test ./...
```
