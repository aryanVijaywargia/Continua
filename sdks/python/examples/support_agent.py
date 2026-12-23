#!/usr/bin/env python3
"""A support agent: Claude decides which tools to call, and Continua records each step.

It needs a running server (`continua`), `pip install anthropic` and an ANTHROPIC_API_KEY:

    python examples/support_agent.py ticket-17

Stop it with Ctrl+C when it says "paying 20 for the order 4411", and run it again with the same
ticket. It asks Claude only for what is left, and the customer gets one refund and one mail. When
it stopped inside a tool that writes, it waits for you to say what happened.

A ticket that is done raises RunEndedError. Use another one then.
"""

from __future__ import annotations

import json
import sys
from collections.abc import Callable
from typing import Any

import anthropic

import continua

MODEL = "claude-opus-5-6"
TASK = "Handle the ticket {ticket}. Refund the order if it arrived broken, and tell the customer."


def tool(name: str, description: str, **parameters: str) -> anthropic.types.ToolParam:
    """Describe a tool to Claude. Each parameter has a JSON type."""
    schema: dict[str, object] = {
        "type": "object",
        "properties": {key: {"type": kind} for key, kind in parameters.items()},
        "required": list(parameters),
    }
    return {"name": name, "description": description, "input_schema": schema}


# A read can run again: it changes nothing.
@continua.tool(effect="read")
def read_ticket(ticket: str) -> dict[str, Any]:
    print(f"  reading {ticket}")
    return {"text": "The lamp of my order 4411 arrived broken.", "order": "4411", "paid": 20}


# A write has an effect outside of the program. The journal makes sure that it runs once.
@continua.tool
def refund(order: str, amount: int) -> str:
    print(f"  paying {amount} for the order {order}")
    return f"Paid {amount}"


@continua.tool
def send_mail(ticket: str, text: str) -> str:
    print(f"  sending a mail about {ticket}: {text}")
    return "Sent"


TOOLS = [
    tool("read_ticket", "Read a support ticket and its order.", ticket="string"),
    tool("refund", "Pay money back for an order.", order="string", amount="integer"),
    tool("send_mail", "Send a mail to the customer of a ticket.", ticket="string", text="string"),
]
FUNCTIONS: dict[str, Callable[..., Any]] = {
    "read_ticket": read_ticket,
    "refund": refund,
    "send_mail": send_mail,
}


def main(ticket: str, client: anthropic.Anthropic) -> str:
    """Let Claude call tools until it is done, and return what it says at the end."""
    client = continua.wrap(client)
    messages: list[anthropic.types.MessageParam] = [
        {"role": "user", "content": TASK.format(ticket=ticket)}
    ]
    with continua.run("support-agent", key=ticket):
        while True:
            answer = client.messages.create(
                model=MODEL, max_tokens=16000, tools=TOOLS, messages=messages
            )
            if answer.stop_reason == "end_turn":
                return "".join(block.text for block in answer.content if block.type == "text")
            if answer.stop_reason != "tool_use":
                # This answer is recorded, so the same ticket gets it again. To ask Claude again,
                # fork the run before it: `continua run --fork RUN_ID --through STEP -- ...`.
                raise RuntimeError(f"Claude stopped early: {answer.stop_reason}")
            messages.append({"role": "assistant", "content": answer.content})
            results: list[anthropic.types.ToolResultBlockParam] = []
            for block in answer.content:
                if block.type == "tool_use":
                    print(f"Claude calls {block.name}({json.dumps(block.input)})")
                    result = FUNCTIONS[block.name](**block.input)
                    results.append(
                        {
                            "type": "tool_result",
                            "tool_use_id": block.id,
                            "content": json.dumps(result),
                        }
                    )
            messages.append({"role": "user", "content": results})


if __name__ == "__main__":
    print(main(sys.argv[1] if len(sys.argv) > 1 else "ticket-17", anthropic.Anthropic()))
