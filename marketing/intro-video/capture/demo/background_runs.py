"""Other short agent runs, so the lists in the video are not empty."""

from random import Random
from time import sleep

from continua import Continua, TraceContext, session, span

RUNS = [
    ("ticket-1031", "support_agent", ["plan", "lookup_order", "write_reply"]),
    ("ticket-1033", "support_agent", ["plan", "search_help_center", "write_reply"]),
    ("digest-dec", "weekly_digest", ["load_tickets", "summarize", "send_email"]),
    ("ticket-1036", "support_agent", ["plan", "lookup_order", "track_parcel"]),
    ("ticket-1038", "triage_agent", ["classify", "assign_team"]),
    ("ticket-1039", "support_agent", ["plan", "search_help_center", "write_reply"]),
    ("ticket-1040", "triage_agent", ["classify", "assign_team"]),
    ("ticket-1041", "support_agent", ["plan", "lookup_order", "write_reply"]),
]
LLM = {"plan", "write_reply", "summarize", "classify"}

if __name__ == "__main__":
    rnd = Random(7)
    Continua.init(project="support-bot")
    for ticket, name, steps in RUNS:
        with session(ticket, user_id="maya"), TraceContext(name=name) as t:
            t.set_input({"ticket": ticket})
            for step in steps:
                with span(step, kind="llm" if step in LLM else "tool") as s:
                    sleep(rnd.uniform(0.15, 0.7))
                    if step in LLM:
                        s.set_model("gpt-4.1-mini", provider="openai")
                        s.set_tokens(prompt=rnd.randint(150, 600), completion=rnd.randint(20, 180))
                        s.set_cost(round(rnd.uniform(0.0001, 0.0009), 6))
