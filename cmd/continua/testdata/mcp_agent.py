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
    # By default the SDK gives the server only a few variables, and no CONTINUA_ENDPOINT.
    server = StdioServerParameters(command=command, args=args, env=dict(os.environ))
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
