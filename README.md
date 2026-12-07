# Fiber MCP

用于 Nervos Fiber 节点排障的只读 MCP 服务。可以和 `fiber-rpc-proxy` 并行部署，业务请求继续走原生 RPC。MCP 客户端通过固定别名查询指定节点，同名的 Fiber 节点或同一网络上的多个节点也可以分别管理。

## 安装

需要 Python 3.11 或以上版本。

```bash
python3 -m venv .venv
.venv/bin/pip install .
cp fiber-mcp.example.toml fiber-mcp.toml
```

把示例节点换成实际的 RPC 地址，删除不使用的示例节点。每个 `[nodes.<别名>]` 对应一个节点，别名由运维配置，建议用网络、角色和序号组成，例如 `mainnet-public-1`。如果同一个域名后面挂了多个节点，为每个别名配置独立的上游地址或代理路径，才能确定实际查询的是哪台节点。

```toml
timeout_seconds = 5

[nodes.mainnet-public-1]
network = "mainnet"
role = "public"
rpc_url = "http://127.0.0.1:8227"
# token_env = "FIBER_MAINNET_PUBLIC_1_TOKEN"
```

如果上游启用了 Biscuit，取消 `token_env` 的注释并为 MCP 进程注入对应的环境变量。程序会发送 `Authorization: Bearer <token>`。按工具需要为 token 授予 `node`、`peers`、`channels`、`graph`、`payments`、`invoices` 的只读权限。跨主机访问携带 token 的上游时使用 HTTPS。

## 接入 MCP 客户端

本机客户端可使用 stdio，把以下配置中的路径换成实际绝对路径。带 Biscuit 的节点需要确保客户端启动的 MCP 进程继承或注入 token 环境变量。

```json
{
  "mcpServers": {
    "fiber": {
      "command": "/opt/fiber-mcp/.venv/bin/fiber-mcp",
      "args": ["--config", "/opt/fiber-mcp/fiber-mcp.toml"]
    }
  }
}
```

支持 Streamable HTTP 的客户端可连接 `http://127.0.0.1:8765/mcp`。

```bash
.venv/bin/fiber-mcp --config fiber-mcp.toml --transport streamable-http --port 8765
```

HTTP 模式只监听回环地址，供本机客户端使用。远程运维可通过 SSH 本地转发访问。若接入反向代理，请在代理侧限制调用方身份和网络范围。MCP 工具返回的通道余额、私有拓扑和支付状态属于运维数据。

## 工具

先调用 `list_nodes` 查找别名，再调用例如 `node_info({"node":"mainnet-public-1"})`。所有上游查询的响应都带有所选节点的别名、网络和角色。RPC 请求只发往该别名配置的上游。

| 工具 | 用途 |
| --- | --- |
| `list_nodes` | 查看已配置的别名、网络、角色 |
| `node_info` | 检查 RPC 响应，查看版本、公钥及特性 |
| `list_peers` | 查看已连接的对端 |
| `list_channels` | 查看本地通道，支持公钥、已关闭或待开通状态筛选 |
| `graph_nodes` / `graph_channels` | 分页查看该节点看到的公共网络图 |
| `get_payment` / `list_payments` | 查看本地支付状态、路由和失败信息 |
| `get_invoice` | 按支付哈希查看发票状态、币种与金额 |

分页工具默认返回最多 15 条，`limit` 可设为 1–100。按相同节点和查询条件，把返回的 `last_cursor` 传回 `after` 获取下一页。空列表表示没有更多记录。`list_channels` 的 `include_closed` 和 `only_pending` 互斥。上游响应最大为 1 MiB，超限时可缩小分页大小或用对端公钥筛选通道。支付结果省略 preimage 和自定义记录，发票查询仅返回诊断摘要。

RPC 定义参考 [Fiber v0.9.1](https://github.com/nervosnetwork/fiber/blob/v0.9.1/crates/fiber-lib/src/rpc/README.md) 和 [Fiber v0.11.0-rc2](https://github.com/nervosnetwork/fiber/blob/v0.11.0-rc2/crates/fiber-lib/src/rpc/README.md)。各节点需要启用所调用工具对应的 RPC 模块。

## 测试

```bash
.venv/bin/python -m unittest discover -s tests -v
```
