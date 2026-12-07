import asyncio
import json
import os
import sys
import tempfile
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from socket import socket
from threading import Thread
from unittest.mock import patch

from mcp import Client, StdioServerParameters

from fiber_mcp.config import load_settings
from fiber_mcp.rpc import FiberRPC, FiberRPCError

PAYMENT_HASH = "ab" * 32


class MockFiber(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.requests.append((self.path, self.headers.get("Authorization"), request))
        if self.path == "/redirect":
            self.send_response(307)
            self.send_header("Location", "/mainnet")
            self.end_headers()
            return
        reply = {"jsonrpc": "2.0", "id": request["id"]}
        if self.path == "/rpc-error":
            reply["error"] = {"code": -32601, "message": "private diagnostic data"}
        elif request["method"] == "graph_channels":
            reply["result"] = {"channels": [], "last_cursor": "0x01"}
        elif request["method"] == "get_payment":
            reply["result"] = {"status": "Failed", "payment_preimage": "private preimage", "fee": "0x0"}
        else:
            reply["result"] = {"version": "mock"}
        body = json.dumps(reply).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class FiberMCPIntegrationTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        upstream = ThreadingHTTPServer(("127.0.0.1", 0), MockFiber)
        upstream.requests = []
        thread = Thread(target=upstream.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(thread.join)
        self.addCleanup(upstream.server_close)
        self.addCleanup(upstream.shutdown)
        self.requests = upstream.requests

        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.config_path = Path(tmp.name) / "fiber-mcp.toml"
        self.config_path.write_text(
            f"""
[nodes.mainnet-public-1]
network = "mainnet"
role = "public"
rpc_url = "http://127.0.0.1:{upstream.server_port}/mainnet"
token_env = "FIBER_TEST_TOKEN"

[nodes.testnet-bootnode-1]
network = "testnet"
role = "bootnode"
rpc_url = "http://127.0.0.1:{upstream.server_port}/testnet"

[nodes.redirect]
network = "testnet"
role = "public"
rpc_url = "http://127.0.0.1:{upstream.server_port}/redirect"
token_env = "FIBER_TEST_TOKEN"

[nodes.rpc-error]
network = "testnet"
role = "public"
rpc_url = "http://127.0.0.1:{upstream.server_port}/rpc-error"
""",
            encoding="utf-8",
        )

    def client(self):
        return Client(StdioServerParameters(
            command=sys.executable,
            args=["-m", "fiber_mcp.server", "--config", str(self.config_path)],
            env={"FIBER_TEST_TOKEN": "test-token"},
        ))

    async def test_stdio_discovery_and_routing(self):
        async with self.client() as client:
            tools = (await client.list_tools()).tools
            self.assertEqual(
                {tool.name for tool in tools},
                {"list_nodes", "node_info", "list_peers", "list_channels", "graph_nodes",
                 "graph_channels", "list_payments", "get_payment", "get_invoice"},
            )
            self.assertTrue(all(tool.annotations.read_only_hint for tool in tools))
            discovery = (await client.call_tool("list_nodes")).structured_content["nodes"]
            self.assertEqual(discovery[0], {"name": "mainnet-public-1", "network": "mainnet", "role": "public"})
            self.assertEqual(self.requests, [])

            info = await client.call_tool("node_info", {"node": "mainnet-public-1"})
            self.assertEqual(info.structured_content["node"], discovery[0])
            path, token, request = self.requests[0]
            self.assertEqual((path, token), ("/mainnet", "Bearer test-token"))
            self.assertEqual((request["method"], request["params"]), ("node_info", []))

            query = {"node": "testnet-bootnode-1", "limit": 16, "after": "0x01"}
            page = await client.call_tool("graph_channels", query)
            self.assertEqual(page.structured_content["result"]["last_cursor"], "0x01")
            path, token, request = self.requests[1]
            self.assertEqual((path, token), ("/testnet", None))
            self.assertEqual(request["params"], [{"limit": "0x10", "after": "0x01"}])

            payment = await client.call_tool("get_payment", {"node": "mainnet-public-1", "payment_hash": PAYMENT_HASH})
            self.assertEqual(payment.structured_content["result"], {"status": "Failed", "fee": "0x0"})
            self.assertEqual(self.requests[2][2]["params"], [{"payment_hash": "0x" + PAYMENT_HASH}])

    async def test_invalid_queries_never_reach_upstream(self):
        async with self.client() as client:
            for tool, args in [
                ("node_info", {"node": "missing"}),
                ("node_info", {"node": "https://example.com"}),
                ("graph_nodes", {"node": "mainnet-public-1", "limit": 101}),
                ("list_channels", {"node": "mainnet-public-1", "include_closed": True, "only_pending": True}),
                ("send_payment", {"node": "mainnet-public-1"}),
            ]:
                with self.subTest(tool=tool, args=args):
                    result = await client.call_tool(tool, args)
                    self.assertTrue(result.is_error)
        self.assertEqual(self.requests, [])

    async def test_redirect_and_rpc_errors(self):
        async with self.client() as client:
            redirect = await client.call_tool("node_info", {"node": "redirect"})
            self.assertTrue(redirect.is_error)
            self.assertIn("upstream HTTP 307", redirect.content[0].text)
            error = await client.call_tool("node_info", {"node": "rpc-error"})
            self.assertTrue(error.is_error)
            self.assertIn("method unavailable (-32601)", error.content[0].text)
            self.assertNotIn("private diagnostic data", error.content[0].text)
        self.assertEqual([path for path, _token, _request in self.requests], ["/redirect", "/rpc-error"])

    async def test_streamable_http(self):
        with socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        server = await asyncio.create_subprocess_exec(
            sys.executable, "-m", "fiber_mcp.server", "--config", str(self.config_path),
            "--transport", "streamable-http", "--port", str(port),
            env={**os.environ, "FIBER_TEST_TOKEN": "test-token"},
            stdout=asyncio.subprocess.DEVNULL,
        )
        try:
            async with asyncio.timeout(10):
                while True:
                    if server.returncode is not None:
                        self.fail(f"HTTP server exited with code {server.returncode}")
                    try:
                        _, writer = await asyncio.open_connection("127.0.0.1", port)
                    except ConnectionRefusedError:
                        await asyncio.sleep(0.05)
                    else:
                        writer.close()
                        await writer.wait_closed()
                        break
            url = f"http://127.0.0.1:{port}/mcp"
            with patch.dict(os.environ, {"NO_PROXY": "*", "no_proxy": "*"}):
                for mode in ("auto", "legacy"):
                    async with Client(url, mode=mode, read_timeout_seconds=5) as client:
                        self.assertEqual(len((await client.list_tools()).tools), 9)
                        info = await client.call_tool("node_info", {"node": "mainnet-public-1"})
                        self.assertEqual(info.structured_content["result"], {"version": "mock"})
        finally:
            if server.returncode is None:
                server.terminate()
                try:
                    await asyncio.wait_for(server.wait(), timeout=5)
                except TimeoutError:
                    server.kill()
                    await server.wait()

    async def test_rpc_allowlist_and_missing_bearer_token(self):
        with patch.dict(os.environ, {"FIBER_TEST_TOKEN": ""}):
            with self.assertRaisesRegex(ValueError, "FIBER_TEST_TOKEN"):
                load_settings(self.config_path)
        with patch.dict(os.environ, {"FIBER_TEST_TOKEN": "test-token"}):
            rpc = FiberRPC(load_settings(self.config_path))
        with self.assertRaisesRegex(FiberRPCError, "read-only allowlist"):
            await rpc.call("mainnet-public-1", "send_payment")
        self.assertEqual(self.requests, [])
