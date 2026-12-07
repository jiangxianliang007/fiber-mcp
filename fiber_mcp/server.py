import argparse
import os
from pathlib import Path
from typing import Annotated, Any, Literal

from mcp.server import MCPServer
from mcp.types import ToolAnnotations
from pydantic import Field

from .config import Settings, load_settings
from .rpc import FiberRPC, FiberRPCError

NodeAlias = Annotated[
    str,
    Field(pattern=r"^[a-z0-9][a-z0-9_-]{0,62}$", description="Configured node alias from list_nodes"),
]
PaymentHash = Annotated[str, Field(pattern=r"^(0x)?[0-9a-fA-F]{64}$")]
Pubkey = Annotated[str, Field(pattern=r"^(0x)?0[23][0-9a-fA-F]{64}$")]
GraphCursor = Annotated[str, Field(pattern=r"^0x(?:[0-9a-fA-F]{2})*$", max_length=2048)]
PageSize = Annotated[int, Field(strict=True, ge=1, le=100)]
PaymentStatus = Literal["Created", "Inflight", "Success", "Failed"]

READ_ONLY = ToolAnnotations(
    read_only_hint=True, destructive_hint=False, idempotent_hint=True, open_world_hint=False
)


def payment_details(payment: dict) -> dict[str, Any]:
    return {key: value for key, value in payment.items() if key not in {"payment_preimage", "custom_records"}}


def create_server(settings: Settings) -> MCPServer:
    rpc = FiberRPC(settings)
    server = MCPServer(
        "fiber-mcp",
        version="0.1.0",
        instructions="Call list_nodes to find a configured alias. Specify that alias in each diagnostic query.",
    )

    @server.tool(annotations=READ_ONLY, structured_output=True)
    def list_nodes() -> dict[str, list[dict[str, str]]]:
        """List configured Fiber node aliases, networks and roles. This does not make an RPC request."""
        return {"nodes": [settings.nodes[name].metadata() for name in sorted(settings.nodes)]}

    @server.tool(annotations=READ_ONLY, structured_output=True)
    async def node_info(node: NodeAlias) -> dict[str, Any]:
        """Check if the selected node's RPC responds and read its version, identity and features."""
        return await rpc.call(node, "node_info")

    @server.tool(annotations=READ_ONLY, structured_output=True)
    async def list_peers(node: NodeAlias) -> dict[str, Any]:
        """List peers currently connected to the selected node."""
        return await rpc.call(node, "list_peers")

    @server.tool(annotations=READ_ONLY, structured_output=True)
    async def list_channels(
        node: NodeAlias, pubkey: Pubkey | None = None, include_closed: bool = False, only_pending: bool = False
    ) -> dict[str, Any]:
        """Read local channel states, optionally filtered by peer key or opening state."""
        if include_closed and only_pending:
            raise FiberRPCError("include_closed and only_pending are mutually exclusive")
        params = {"include_closed": include_closed, "only_pending": only_pending}
        if pubkey is not None:
            params["pubkey"] = pubkey.removeprefix("0x")
        return await rpc.call(node, "list_channels", params)

    @server.tool(annotations=READ_ONLY, structured_output=True)
    async def graph_nodes(node: NodeAlias, limit: PageSize = 15, after: GraphCursor | None = None) -> dict[str, Any]:
        """Read one page of public nodes from the selected node's graph. Reuse last_cursor as after."""
        params = {"limit": hex(limit)}
        if after is not None:
            params["after"] = after
        return await rpc.call(node, "graph_nodes", params)

    @server.tool(annotations=READ_ONLY, structured_output=True)
    async def graph_channels(node: NodeAlias, limit: PageSize = 15, after: GraphCursor | None = None) -> dict[str, Any]:
        """Read one page of public channels in the selected node's graph. Reuse last_cursor as after."""
        params = {"limit": hex(limit)}
        if after is not None:
            params["after"] = after
        return await rpc.call(node, "graph_channels", params)

    @server.tool(annotations=READ_ONLY, structured_output=True)
    async def get_payment(node: NodeAlias, payment_hash: PaymentHash) -> dict[str, Any]:
        """Look up a local payment's status, route and failure details by payment hash."""
        response = await rpc.call(node, "get_payment", {"payment_hash": "0x" + payment_hash.removeprefix("0x")})
        response["result"] = payment_details(response["result"])
        return response

    @server.tool(annotations=READ_ONLY, structured_output=True)
    async def list_payments(
        node: NodeAlias, limit: PageSize = 15, status: PaymentStatus | None = None, after: PaymentHash | None = None
    ) -> dict[str, Any]:
        """Read one page of local payments, optionally filtered by status. Reuse last_cursor as after."""
        params = {"limit": hex(limit)}
        if status is not None:
            params["status"] = status
        if after is not None:
            params["after"] = "0x" + after.removeprefix("0x")
        response = await rpc.call(node, "list_payments", params)
        payments = response["result"].get("payments")
        if not isinstance(payments, list) or any(not isinstance(payment, dict) for payment in payments):
            raise FiberRPCError(f"{node}/list_payments: invalid upstream payment list")
        response["result"]["payments"] = [payment_details(payment) for payment in payments]
        return response

    @server.tool(annotations=READ_ONLY, structured_output=True)
    async def get_invoice(node: NodeAlias, payment_hash: PaymentHash) -> dict[str, Any]:
        """Read a local invoice's status, currency and amount by payment hash."""
        payment_hash = "0x" + payment_hash.removeprefix("0x")
        response = await rpc.call(node, "get_invoice", {"payment_hash": payment_hash})
        result = response["result"]
        invoice = result.get("invoice")
        if not isinstance(invoice, dict) or "status" not in result:
            raise FiberRPCError(f"{node}/get_invoice: invalid upstream invoice")
        response["result"] = {
            "payment_hash": payment_hash,
            "status": result["status"],
            "currency": invoice.get("currency"),
            "amount": invoice.get("amount"),
        }
        return response

    return server


def main() -> None:
    parser = argparse.ArgumentParser(description="Read-only MCP server for Fiber nodes")
    parser.add_argument("--config", type=Path, default=os.environ.get("FIBER_MCP_CONFIG", "fiber-mcp.toml"))
    parser.add_argument("--transport", choices=("stdio", "streamable-http"), default="stdio")
    parser.add_argument("--port", type=int, default=8765, help="Local Streamable HTTP port")
    args = parser.parse_args()
    if not 1 <= args.port <= 65535:
        parser.error("--port must be between 1 and 65535")
    try:
        settings = load_settings(args.config)
    except (OSError, ValueError) as exc:
        parser.error(str(exc))

    server = create_server(settings)
    if args.transport == "stdio":
        server.run()
    else:
        server.run("streamable-http", host="127.0.0.1", port=args.port, stateless_http=True, json_response=True)


if __name__ == "__main__":
    main()
