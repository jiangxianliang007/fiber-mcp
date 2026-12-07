import math
import os
import re
import tomllib
from dataclasses import dataclass, field
from pathlib import Path

import httpx


@dataclass(frozen=True)
class Node:
    name: str
    network: str
    role: str
    rpc_url: httpx.URL = field(repr=False)
    token: str | None = field(default=None, repr=False)

    def metadata(self) -> dict[str, str]:
        return {"name": self.name, "network": self.network, "role": self.role}


@dataclass(frozen=True)
class Settings:
    nodes: dict[str, Node]
    timeout_seconds: float


def load_settings(path: Path) -> Settings:
    with path.open("rb") as config:
        data = tomllib.load(config)

    unknown_keys = data.keys() - {"nodes", "timeout_seconds"}
    if unknown_keys:
        raise ValueError("Expected only 'nodes' and 'timeout_seconds' at the top level")
    timeout = data.get("timeout_seconds", 5)
    if type(timeout) not in (int, float) or not 0 < timeout <= 60 or not math.isfinite(timeout):
        raise ValueError("timeout_seconds must be greater than 0 and at most 60")

    definitions = data.get("nodes")
    if not isinstance(definitions, dict) or not definitions:
        raise ValueError("Configure at least one node under [nodes.<name>]")

    nodes = {}
    for name, values in definitions.items():
        if not re.fullmatch(r"[a-z0-9][a-z0-9_-]{0,62}", name):
            raise ValueError("Node names must use lowercase letters, digits, hyphens or underscores")
        if not isinstance(values, dict) or values.keys() - {"network", "role", "rpc_url", "token_env"}:
            raise ValueError(f"Invalid node settings for {name}")

        for key in ("network", "role", "rpc_url"):
            value = values.get(key)
            if not isinstance(value, str) or not value.strip():
                raise ValueError(f"Node {name} requires a nonempty {key}")
        try:
            url = httpx.URL(values["rpc_url"])
        except (httpx.InvalidURL, ValueError):
            raise ValueError(f"Invalid rpc_url for {name}") from None
        if url.scheme not in {"http", "https"} or not url.host or url.userinfo or url.query or url.fragment:
            raise ValueError(f"Node {name} requires an HTTP(S) URL without credentials, query or fragment")

        token = None
        if "token_env" in values:
            env_name = values["token_env"]
            if not isinstance(env_name, str) or not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", env_name):
                raise ValueError(f"Invalid token_env for {name}")
            token = os.environ.get(env_name)
            if not token or not re.fullmatch(r"[A-Za-z0-9._~+/=-]+", token):
                raise ValueError(f"Set {env_name} to a valid Bearer token for {name}")

        nodes[name] = Node(name, values["network"], values["role"], url, token)

    return Settings(nodes, float(timeout))
