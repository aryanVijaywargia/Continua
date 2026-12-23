"""A small MCP server over stdio. Each call of a tool leaves a line in the file of the first
argument. It speaks the protocol itself, so it runs with each version of the mcp package.
"""

from __future__ import annotations

import json
import sys
import time
from typing import Any


def call(name: str, arguments: dict[str, Any]) -> dict[str, Any]:
    with open(sys.argv[1], "a") as file:
        file.write(f"{name}\n")
    if name == "die":
        sys.exit(1)
    if name == "slow":
        time.sleep(60)
    if name == "refuse":
        return {"error": {"code": -32602, "message": f"No (such) note: {arguments}"}}
    text = {"type": "text", "text": json.dumps(arguments, ensure_ascii=False)}
    return {"result": {"content": [text], "isError": name == "fail"}}


def answer(method: str, params: dict[str, Any]) -> dict[str, Any]:
    if method == "initialize":
        return {
            "result": {
                "protocolVersion": params["protocolVersion"],
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "notebook", "version": "1"},
            }
        }
    if method == "tools/list":
        names = ("write", "fail", "refuse", "die", "slow")
        tools = [{"name": name, "inputSchema": {"type": "object"}} for name in names]
        return {"result": {"tools": tools}}
    if method == "tools/call":
        return call(params["name"], params.get("arguments") or {})
    return {"error": {"code": -32601, "message": f"unknown method {method}"}}


for line in sys.stdin:
    message = json.loads(line)
    if "id" in message:
        reply = answer(message["method"], message.get("params", {}))
        print(json.dumps({"jsonrpc": "2.0", "id": message["id"], **reply}), flush=True)
