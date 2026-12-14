"""Engine v2 prototype test agent (#579): the unmodified Python MCP client (mcp SDK).

Usage: AGENT_SERVER_CMD='["continua", "mcp", "wrap", ...]' agent.py '<calls JSON>'

Each call is {"tool", "args", "progress": bool, "timeout_s": float} or {"list": true}.
Prints one JSON event per line. AGENT_PASS_ENV=1 passes the whole environment to the
server; by default the SDK passes its reduced default environment.
"""

import asyncio
import json
import os
import sys
import time
from datetime import timedelta

from mcp import ClientSession, StdioServerParameters
from mcp.client.stdio import stdio_client


def emit(**fields):
    print(json.dumps(fields), flush=True)


async def main():
    cmd = json.loads(os.environ["AGENT_SERVER_CMD"])
    calls = json.loads(sys.argv[1])
    env = dict(os.environ) if os.environ.get("AGENT_PASS_ENV") == "1" else None
    params = StdioServerParameters(command=cmd[0], args=cmd[1:], env=env)
    async with stdio_client(params) as (read, write):
        async with ClientSession(read, write) as session:
            init = await session.initialize()
            emit(event="ready", protocol=init.protocolVersion, pid=os.getpid())
            for c in calls:
                if c.get("list"):
                    tools = await session.list_tools()
                    emit(event="tools", names=[t.name for t in tools.tools])
                    continue
                progress = []

                async def on_progress(value, total, message, progress=progress):
                    progress.append(value)

                callback = on_progress if c.get("progress") else None
                timeout = timedelta(seconds=c["timeout_s"]) if c.get("timeout_s") else None
                start = time.monotonic()
                try:
                    res = await session.call_tool(
                        c["tool"], c.get("args", {}), read_timeout_seconds=timeout, progress_callback=callback
                    )
                    emit(
                        event="result",
                        tool=c["tool"],
                        is_error=res.isError,
                        text=[x.text for x in res.content if x.type == "text"],
                        structured=res.structuredContent,
                        elapsed_s=time.monotonic() - start,
                        progress=len(progress),
                    )
                except Exception as exc:  # the matrix records what the client raises
                    emit(
                        event="exception",
                        tool=c["tool"],
                        error=repr(exc),
                        elapsed_s=time.monotonic() - start,
                        progress=len(progress),
                    )
            linger = float(os.environ.get("AGENT_LINGER_S", "0"))
            if linger:
                await asyncio.sleep(linger)


asyncio.run(main())
