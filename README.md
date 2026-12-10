# Fiber MCP

用于 Nervos Fiber 节点排障的只读 MCP 服务。使用 Go 和官方 MCP Go SDK，提供 Streamable HTTP。

## 快速开始

1. 选择 [Docker Compose](#docker-compose) 或 [下载二进制](#下载二进制)，准备 `config.yaml` 和 `.env` 后启动。
2. 按 [接入 AI Agent](#接入-ai-agent) 配置 `/mcp` 地址和 Bearer token。
3. 发一条任务来验证节点连通性：

   > 请使用 `fiber-mcp` 调用 `check_nodes`，检查所有已配置节点。按节点列出 RPC 状态、响应耗时和 Fiber 版本，并指出哪些节点没能检查。

## 查询流程

```mermaid
sequenceDiagram
    participant Agent as AI 智能体
    participant MCP as Fiber MCP
    participant Fiber as Fiber 节点
    Agent->>MCP: list_nodes
    MCP-->>Agent: 返回已配置的节点名称
    Agent->>MCP: 按节点名称调用查询工具
    MCP->>Fiber: 转发只读 JSON-RPC 请求
    Fiber-->>MCP: 返回查询结果
    MCP-->>Agent: 返回节点名称和结果
```

智能体通过 Streamable HTTP 访问 `/mcp`，使用 `FIBER_MCP_TOKEN` 鉴权。Fiber MCP 按 `config.yaml` 选择上游节点，需要 Biscuit 鉴权的节点使用各自的 token。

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

宿主机默认监听 `8765`，容器端口固定为 `8765`。如需使用其他端口，只在 `.env` 填写宿主机端口。

```dotenv
FIBER_MCP_PORT=80
```

改成 `80` 后，客户端使用 `http://宿主机地址/mcp`。如果改成其他非默认 HTTP 端口，请在客户端和 Prometheus 的地址中写上对应端口。

```bash
docker compose up -d --pull always
```

Compose 默认使用 `ghcr.io/jiangxianliang007/fiber-mcp:latest`。可以在 `.env` 通过 `FIBER_MCP_IMAGE` 指定版本标签。生产部署可以固定镜像 digest。先将 `FIBER_MCP_RELEASE_TAG` 设为目标版本标签，查询多架构镜像的 digest，再将输出的 `sha256:...` 填入 `.env`。

```bash
docker buildx imagetools inspect ghcr.io/jiangxianliang007/fiber-mcp:$FIBER_MCP_RELEASE_TAG
```

```dotenv
FIBER_MCP_IMAGE=ghcr.io/jiangxianliang007/fiber-mcp@sha256:<镜像索引的实际 digest>
```

更新 `.env` 后，重新运行 `docker compose up -d --pull always`。

### 下载二进制

在 [GitHub Releases](https://github.com/jiangxianliang007/fiber-mcp/releases) 下载对应平台的压缩包和 `SHA256SUMS`。

| 系统 | x86-64 / Intel | ARM64 / Apple Silicon |
| --- | --- | --- |
| Linux | `linux_amd64` | `linux_arm64` |
| macOS | `darwin_amd64` | `darwin_arm64` |

校验并解压后，将 `config.example.yaml` 复制为 `config.yaml`，将 `.env.example` 复制为同目录的 `.env`。

- 在 `config.yaml` 填节点地址。使用 Biscuit 的节点填写 `token_env`。
- 在 `.env` 填 `FIBER_MCP_TOKEN`。首次部署可运行 `openssl rand -hex 32` 生成入口 token。上游 Biscuit token 也填在 `.env`，变量名与节点的 `token_env` 一致。

准备好两个文件后，执行：

```bash
./fiber-mcp
```

程序会自动读取 `config.yaml` 同目录下的 `.env`。已经设置的环境变量优先。

### 本机编译

推荐 Go 1.27.4，最低要求 Go 1.25。编译前按上面的步骤准备 `config.yaml` 和 `.env`。

```bash
go build -o fiber-mcp ./cmd/fiber-mcp
./fiber-mcp
```

### 命令行参数

| 参数 | 用途 |
| --- | --- |
| `--version` | 查看版本。Release 构建显示版本标签，本机普通编译显示 `dev`。 |
| `--help` | 查看命令行参数。 |
| `--config <路径>` | 读取 YAML 节点配置，默认为 `config.yaml`。 |
| `--listen <地址:端口>` | 覆盖 YAML 的 `listen`。在 Compose 中修改宿主机端口请用 `FIBER_MCP_PORT`。 |
| `--token-file <路径>` | 从文件读取 MCP 入口 token。指定后优先于 `FIBER_MCP_TOKEN`。 |

`--version` 和 `--help` 可在部署前运行。使用 token 文件时，只写入 token 本身，将文件权限设为 `600`，再启动：

```bash
./fiber-mcp --config config.yaml --token-file /path/to/fiber-mcp.token
```

每个 Fiber 节点的 Biscuit token 仍通过 `config.yaml` 的 `token_env` 引用。查看 Compose 镜像的版本可执行 `docker compose run --rm --no-deps fiber-mcp --version`。

## 接入 AI Agent

使用 **Streamable HTTP** 连接 `http://127.0.0.1:8765/mcp`，鉴权使用 `Authorization: Bearer <FIBER_MCP_TOKEN>`。客户端在其他主机或容器内运行时，填该客户端能访问的 MCP 地址。

### Claude Code

在要使用的项目目录运行以下命令。先在当前 Shell 中导出与服务端一致的 `FIBER_MCP_TOKEN`。

```bash
claude mcp add-json --scope local fiber-mcp \
  '{"type":"http","url":"http://127.0.0.1:8765/mcp","headers":{"Authorization":"Bearer ${FIBER_MCP_TOKEN}"}}'
claude mcp list
```

### Codex CLI（终端）

ChatGPT 网页端的自定义 MCP 配置界面没有固定 Bearer token 的入口。以下配置供终端里的 Codex CLI 使用。

在 `~/.codex/config.toml` 中加入以下配置，并在启动 Codex 的环境里设置 `FIBER_MCP_TOKEN`。

```toml
[mcp_servers.fiber_mcp]
url = "http://127.0.0.1:8765/mcp"
bearer_token_env_var = "FIBER_MCP_TOKEN"
```

### n8n

将 **MCP Client Tool** 连接到 **AI Agent** 的工具端口。传输方式选 **Streamable HTTP**，在 **Endpoint** 填 MCP 地址，鉴权选 **Bearer Auth**，在凭证中填写 `FIBER_MCP_TOKEN` 的值。

### Multica

在 Multica 智能体的 MCP 配置里，添加或编辑 `fiber-mcp`，选择 **可视化配置**。

| 字段 | 填写内容 |
| --- | --- |
| 连接方式 | **Streamable HTTP** |
| 服务地址 | Multica runner 能访问的 MCP 地址，以 `/mcp` 结尾。同一台机器上可用 `http://127.0.0.1:8765/mcp`。 |
| HTTP 请求头名称（左侧） | `Authorization` |
| HTTP 请求头值（右侧） | `Bearer <实际 token>` |

从 Fiber MCP 服务端的 `.env` 取 `FIBER_MCP_TOKEN` 的值。填写时保留 `Bearer` 和后面的一个空格，把 `<实际 token>` 整段换成实际值。`Bearer` 填在右侧，左侧填 `Authorization`。

保存后，在使用该智能体的新任务中输入「调用 `fiber-mcp` 的 `list_nodes`，列出节点名称和数量」。如果出现 `Dynamic Client Registration rejected (HTTP 404)`，先检查请求头名称、`Bearer` 前缀和 `/mcp` 地址。

### 使用示例

> 请使用 `fiber-mcp` MCP 服务。先调用 `list_nodes` 获取已配置的节点，再对返回的每个节点调用 `node_info`，按节点列出 Fiber 版本和公钥。

> 请使用 `fiber-mcp` MCP 服务排查通道开通问题。先调用 `list_nodes` 获取已配置的节点，再对返回的每个节点调用 `list_peers` 和 `list_channels`。查询通道时传入 `only_pending=true`，按节点列出当前连接的对端，以及待开通通道的 ID、状态和对端公钥。

## 工具

`list_nodes` 返回已配置的节点名称。调用其他工具时，用 `node` 指定其中一个名称。

| 工具 | 用途 |
| --- | --- |
| `list_nodes` | 查看已配置的节点名称 |
| `check_nodes` | 并发查询所有配置节点的 RPC 状态、耗时和版本 |
| `node_info` | 检查 RPC 响应，查看版本、公钥和特性 |
| `list_peers` | 查看已连接的对端 |
| `list_channels` | 查看本地通道，支持对端公钥及待开通、已关闭状态筛选 |
| `graph_nodes` / `graph_channels` | 分页查看公共网络图 |
| `get_payment` / `list_payments` | 查看本地支付状态、路由和失败信息 |
| `get_invoice` | 按支付哈希查看发票状态、币种和金额 |

分页工具的 `limit` 范围是 1–100，默认为 15。使用同一节点和查询条件，将 `last_cursor` 传给下一次调用的 `after`。空列表表示没有更多记录。支付结果省略 preimage 和自定义记录。上游响应限制为 1 MiB，超过时可缩小分页大小或按对端公钥筛选通道。

RPC 定义参考 [Fiber v0.11.0-rc2（预发布）](https://github.com/nervosnetwork/fiber/blob/v0.11.0-rc2/crates/fiber-lib/src/rpc/README.md)。

## 健康检查和 Prometheus

`GET /healthz` 返回 204，表示 MCP 进程正在提供 HTTP 服务。使用 `check_nodes` 检查所有已配置节点，或用 `node_info` 检查单个节点。批量检查最多同时查询 4 台，整批共享 `rpc_timeout`。截止前未检查到的节点标为 `not_checked`。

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

## 许可证

本项目采用 [MIT 许可证](LICENSE)。
