#!/usr/bin/env python3
"""A refund agent that goes on where it stopped.

Start a server with `continua`. Then run this script, and stop it with Ctrl+C between two
refunds. Run it again with the same ticket: the refunds that finished do not run again.

    python examples/durable_run.py ticket-17
"""

from __future__ import annotations

import sys
import time

import continua


@continua.tool(effect="read")
def find_orders(ticket: str) -> list[str]:
    print(f"  reading {ticket}")
    return [f"{ticket}/order-{number}" for number in range(1, 6)]


# Each order has a step name of its own, so the refunds could also run at the same time.
@continua.tool(step="refund-{order}")
def refund(order: str, amount: int) -> dict[str, object]:
    print(f"  paying {amount} for {order}")
    return {"order": order, "paid": amount}


def main() -> None:
    ticket = sys.argv[1] if len(sys.argv) > 1 else "ticket-17"
    with continua.run("refund-agent", key=ticket):
        for order in find_orders(ticket):
            print(refund(order, amount=20))
            time.sleep(1)


if __name__ == "__main__":
    main()
