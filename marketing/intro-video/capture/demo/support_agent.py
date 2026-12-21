"""The sample support agent of the intro video.

It runs for real against a fake payment API, and sends its traces to Continua
with the Python SDK. The model replies are canned. The payment API records a
charge and then answers too late, so the first refund call times out.

    python support_agent.py            # the bug: the retry refunds twice
    python support_agent.py --fixed    # the fix: an idempotency key
"""

import sys
from time import sleep

from continua import Continua, TraceContext, session, span

ORDER = {"order_id": "1042", "amount": "49.00", "currency": "USD"}


class PaymentAPI:
    """Refunds that arrive, with an answer that the first time does not."""

    def __init__(self):
        self.refunds = []
        self.keys = {}
        self.calls = 0

    def refund(self, args):
        self.calls += 1
        key = args.get("idempotency_key")
        if key and key in self.keys:
            refund = self.keys[key]
        else:
            refund = {"refund_id": f"rf_{8813 + len(self.refunds)}", "amount": args["amount"]}
            self.refunds.append(refund)
            if key:
                self.keys[key] = refund
        if self.calls == 1:
            sleep(1.3)
            raise TimeoutError("payments.example did not answer in 1300 ms")
        sleep(0.42)
        total = sum(float(r["amount"]) for r in self.refunds)
        return {"refund_id": refund["refund_id"], "status": "succeeded", "refunds_on_order": len(self.refunds), "total_refunded": f"{total:.2f}"}


def llm(name, prompt, answer, seconds, tokens, cost):
    with span(name, kind="llm") as s:
        sleep(seconds)
        s.set_llm_response(
            model="gpt-4.1-mini", provider="openai",
            messages=[{"role": "user", "content": prompt}],
            response={"role": "assistant", "content": answer},
            tokens_in=tokens[0], tokens_out=tokens[1], cost=cost,
        )
    return answer


def lookup_order(order_id):
    with span("lookup_order", kind="tool") as s:
        sleep(0.31)
        s.set_tool_call("lookup_order", {"order_id": order_id}, ORDER, has_external_side_effect=False)
    return ORDER


def issue_refund(api, args):
    with span("issue_refund", kind="tool") as s:
        s.set_input(args)
        s.effect(
            "refund", has_external_side_effect=True, idempotent="idempotency_key" in args,
            idempotency_key=args.get("idempotency_key"), message="Refund sent to payments.example",
        )
        try:
            result = api.refund(args)
        except TimeoutError as err:
            s.set_error(err)
            return None
        s.set_output(result)
        return result


def support_agent(ticket, fixed):
    llm("plan", ticket, "Look up order 1042, then refund it.", 0.86, (212, 38), 0.000146)
    order = lookup_order("1042")
    args = {"order_id": order["order_id"], "amount": order["amount"]}
    if fixed:
        args["idempotency_key"] = "refund-1042"
    api = PaymentAPI()
    result = issue_refund(api, args) or issue_refund(api, args)
    return llm("write_reply", f"Refund {result['status']}. Tell the customer.",
               "Done! I refunded your $49.00.", 1.12, (301, 24), 0.000159)


if __name__ == "__main__":
    Continua.init(project="support-bot")
    ticket = "Order 1042 arrived broken. I want a refund."
    with session("ticket-1042", user_id="maya"):
        run = TraceContext(name="support_agent")
        run.set_input(ticket)  # SDK 0.2.0 sends the input only at the start of a trace.
        with run:
            reply = support_agent(ticket, "--fixed" in sys.argv)
            run.set_output(reply)
    print(reply)
