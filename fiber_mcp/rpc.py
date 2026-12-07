import json
from typing import Any
from uuid import uuid4

import anyio
import httpx
from mcp.server.mcpserver.exceptions import ToolError

from .config import Settings

READ_ONLY_METHODS = frozenset({
    "node_info",
    "list_peers",
    "list_channels",
    "graph_nodes",
    "graph_channels",
    "get_payment",
    "list_payments",
    "get_invoice",
})
MAX_RESPONSE_BYTES = 1024 * 1024
RPC_ERRORS = {
    -32601: "method unavailable",
    -32602: "invalid parameters",
    -32603: "internal error",
    -32700: "parse error",
}


class FiberRPCError(ToolError):
    pass


class FiberRPC:
    def __init__(self, settings: Settings):
        self.settings = settings

    async def call(self, name: str, method: str, params: dict[str, Any] | None = None) -> dict:
        if method not in READ_ONLY_METHODS:
            raise FiberRPCError("RPC method is outside the read-only allowlist")
        node = self.settings.nodes.get(name)
        if node is None:
            raise FiberRPCError("Unknown Fiber node. Call list_nodes to see configured aliases.")

        label = f"{node.name}/{method}"
        request_id = uuid4().hex
        payload = {
            "jsonrpc": "2.0",
            "id": request_id,
            "method": method,
            "params": [params] if params is not None else [],
        }
        headers = {"Authorization": f"Bearer {node.token}"} if node.token else {}
        body = bytearray()
        try:
            with anyio.fail_after(self.settings.timeout_seconds):
                async with httpx.AsyncClient(
                    timeout=self.settings.timeout_seconds,
                    follow_redirects=False,
                    trust_env=False,
                ) as client:
                    async with client.stream("POST", node.rpc_url, json=payload, headers=headers) as response:
                        if response.status_code in (401, 403):
                            raise FiberRPCError(f"{label}: upstream authorization failed (HTTP {response.status_code})")
                        if not response.is_success:
                            raise FiberRPCError(f"{label}: upstream HTTP {response.status_code}")
                        async for chunk in response.aiter_bytes(chunk_size=65536):
                            if len(body) + len(chunk) > MAX_RESPONSE_BYTES:
                                raise FiberRPCError(f"{label}: upstream response exceeded 1 MiB")
                            body.extend(chunk)
        except (TimeoutError, httpx.TimeoutException):
            raise FiberRPCError(f"{label}: upstream timed out") from None
        except httpx.RequestError:
            raise FiberRPCError(f"{label}: upstream connection or response failed") from None

        try:
            reply = json.loads(body)
        except (ValueError, RecursionError):
            raise FiberRPCError(f"{label}: invalid upstream JSON") from None

        if not isinstance(reply, dict) or reply.get("jsonrpc") != "2.0" or reply.get("id") != request_id:
            raise FiberRPCError(f"{label}: invalid upstream JSON-RPC response")
        if "error" in reply:
            error = reply["error"]
            if "result" in reply or not isinstance(error, dict) or type(error.get("code")) is not int:
                raise FiberRPCError(f"{label}: malformed upstream RPC error")
            code = error["code"]
            raise FiberRPCError(f"{label}: {RPC_ERRORS.get(code, 'RPC error')} ({code})")
        if not isinstance(reply.get("result"), dict):
            raise FiberRPCError(f"{label}: expected an object in the upstream result")
        return {"node": node.metadata(), "result": reply["result"]}
