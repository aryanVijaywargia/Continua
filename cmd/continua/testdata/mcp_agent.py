"""An agent with the MCP client of the official Python SDK (TestWrapWithThePythonClient).

Usage: mcp_agent.py CALLS COMMAND [ARG...]

It starts the MCP server COMMAND, lists the tools, makes each call of the JSON array CALLS
([tool, arguments]) and prints one JSON object with what it got.
"""

import asyncio
import json
import os
import sys

from mcp import ClientSession, StdioServerParameters
from mcp.client.stdio import stdio_client


async def main():
    calls, command, *args = sys.argv[1:]
    # The SDK adds only a few variables of this process, so the server gets no CONTINUA_RUN_ID.
    env = {name: os.environ[name] for name in ("CONTINUA_ENDPOINT", "CONTINUA_TEST_PROGRAM")}
    server = StdioServerParameters(command=command, args=args, env=env)
    async with stdio_client(server) as (read, write), ClientSession(read, write) as session:
        await session.initialize()
        tools = await session.list_tools()
        results = [await session.call_tool(tool, arguments) for tool, arguments in json.loads(calls)]
    print(
        json.dumps(
            {
                "tools": [tool.name for tool in tools.tools],
                "results": [{"error": r.isError, "text": r.content[0].text} for r in results],
            }
        )
    )


asyncio.run(main())
