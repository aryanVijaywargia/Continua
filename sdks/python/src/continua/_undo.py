"""``continua.run(..., on_failure="undo")``: the pass of a block that raised undoes its writes.

The server plans the undo, and gives this program one compensation at a time: the call of the tool
that the policy names in the ``undo`` of a write. A compensation runs as a plain function call. The
server records it, and decides what happens when its outcome is lost.
"""

from __future__ import annotations

import gc
import inspect
import threading
import time
from collections.abc import Callable
from contextvars import ContextVar
from typing import TYPE_CHECKING, Any, Literal
from weakref import WeakSet

from ._journal import Flow, Journal, check_json, encode, logger, text_of
from .exceptions import (
    AuthenticationError,
    ContinuaError,
    JournalError,
    NetworkError,
    ResultNotRecordedError,
    RunBusyError,
    RunEndedError,
)

if TYPE_CHECKING:
    from ._run import Pass

OnFailure = Literal["undo"]

# How long the server holds one request for a compensation.
_POLL_WAIT = 1.0
# How long to wait for the calls that run when the block raises.
_RUNNING_WAIT = 10.0
# How long to ask for a compensation that this program can run and does not get.
_GIVE_UP = 10.0

# True while a compensation runs: the tools that it calls are a part of it, and not steps.
undoing: ContextVar[bool] = ContextVar("continua_undoing", default=False)

# The tools of the program by name. A compensation has only the name.
_tools: dict[str, WeakSet[Callable[..., Any]]] = {}
_lock = threading.Lock()


def register(name: str, tool: Callable[..., Any]) -> None:
    """Keep a function that @continua.tool made."""
    with _lock:
        _tools.setdefault(name, WeakSet()).add(tool)


def is_failure(error: BaseException | None, run_id: str) -> bool:
    """Return whether the error of the block of the run means that the work failed.

    Ctrl+C, a cancellation and an exit stop the program, and it can go on later. So it can when the
    server is away, or when another pass has the run.
    """
    if not isinstance(error, Exception):
        return False
    group = getattr(error, "exceptions", None)
    if group and isinstance(group, tuple) and all(isinstance(e, BaseException) for e in group):
        return any(is_failure(one, run_id) for one in group)
    if isinstance(error, RunBusyError | RunEndedError):
        return error.run_id != run_id
    if isinstance(error, JournalError):
        return Journal.is_final(error)
    if isinstance(error, ResultNotRecordedError):
        return not error.server_away
    return not isinstance(error, AuthenticationError | NetworkError)


class _CannotRunError(Exception):
    """Says why this program cannot run a compensation."""


class Work:
    """One compensation that this program runs."""

    def __init__(self, work: dict[str, Any], is_async: bool) -> None:
        self.given = work
        self.tool: str = work["tool"]
        self.path = f"/v1/runs/{work['run_id']}/calls/{work['seq']}"
        self.client_call_id = work["client_call_id"]
        self.function = _function(self.tool)
        if inspect.iscoroutinefunction(self.function) and not is_async:
            raise _CannotRunError(_is_async(self.tool))
        arguments = work["args"]
        try:
            self.bound = inspect.signature(self.function).bind(**arguments)
        except TypeError as error:
            raise _CannotRunError(
                f"The undo in the policy has the wrong arguments for {self.tool!r}: {error}."
            ) from error
        self.end: dict[str, Any] = {}

    def returned(self, value: Any) -> None:
        try:
            check_json(value, "the result")
            encode(value)
        except (TypeError, ValueError, RecursionError):
            value = None  # the undo ran, and nothing reads its result
        self.end = {"result": value, "is_error": False}

    def raised(self, error: Exception) -> None:
        name, text = type(error).__name__, text_of(error)
        logger.warning("Continua: the undo %s raised %s: %s", self.tool, name, text)
        self.end = {"result": {"type": name, "message": text}, "is_error": True}


def _is_async(tool: str) -> str:
    return (
        f"The tool {tool!r} is async, and the block of the run is not. Use "
        "`async with continua.run(...)`."
    )


def _function(tool: str) -> Callable[..., Any]:
    found = _functions(tool)
    if len(found) > 1:
        gc.collect()  # a tool of a function that ended can still be there
        found = _functions(tool)
    if not found:
        raise _CannotRunError(f"The program has no @continua.tool with the name {tool!r}.")
    if len(found) > 1:
        # They can have the same place and still be for two accounts.
        raise _CannotRunError(
            f"The program has {len(found)} tools with the name {tool!r}, and the undo does not say "
            "which one it is for. Give each one a name of its own: @continua.tool(name=...)."
        )
    function = found[0]
    if next(iter(inspect.signature(function).parameters), "") in ("self", "cls"):
        raise _CannotRunError(f"The tool {tool!r} is a method, and an undo has no object for it.")
    return function


def _functions(tool: str) -> list[Callable[..., Any]]:
    found: list[Callable[..., Any]] = []
    with _lock:
        tools = list(_tools.get(tool, ()))
    for made in tools:
        function: Callable[..., Any] = made.__wrapped__  # type: ignore[attr-defined]
        if not any(function == other for other in found):
            found.append(function)
    return found


class Undo:
    """Undoes the writes of a run, the one that completed last first."""

    def __init__(self, owner: Pass) -> None:
        self._owner = owner
        self._plan: dict[str, Any] = {"items": []}
        # Why this program cannot run the compensation that the plan is at.
        self._refusal = ""
        # The writes that an undo of the console leaves as they are.
        self._left: list[str] = []
        # Whether an error ended it. The next pass goes on with it.
        self.broke_off = False

    def run(self) -> None:
        """Undo the writes of the block that raised. Log what goes wrong: its error goes on."""
        try:
            self._owner.journal.drive(self._start())
            self.go_on()
        except ContinuaError as error:
            self._break_off(error)

    async def arun(self) -> None:
        """Do what ``run`` does, without blocking the event loop."""
        try:
            await self._owner.journal.adrive(self._start())
            await self.ago_on()
        except ContinuaError as error:
            self._break_off(error)

    def go_on(self) -> None:
        """Run the compensations of the undo that began."""
        journal = self._owner.journal
        while (work := journal.drive(self._next(is_async=False))) is not None:
            token = undoing.set(True)
            try:
                result = work.function(*work.bound.args, **work.bound.kwargs)
            except Exception as error:
                work.raised(error)
            else:
                if inspect.iscoroutine(result):  # of a plain function around an async one
                    result.close()
                    journal.drive(self._not_run(work.given, _is_async(work.tool)))
                    return
                work.returned(result)
            finally:
                undoing.reset(token)
            journal.drive(self._report(work))

    async def ago_on(self) -> None:
        """Do what ``go_on`` does, without blocking the event loop."""
        journal = self._owner.journal
        while (work := await journal.adrive(self._next(is_async=True))) is not None:
            token = undoing.set(True)
            try:
                result = work.function(*work.bound.args, **work.bound.kwargs)
                if inspect.isawaitable(result):
                    result = await result
            except Exception as error:
                work.raised(error)
            else:
                work.returned(result)
            finally:
                undoing.reset(token)
            await journal.adrive(self._report(work))

    def _break_off(self, error: ContinuaError) -> None:
        self.broke_off = True
        logger.warning(
            "Continua: the undo of the run %s broke off: %s. To go on with it, %s.",
            self._owner.run_id,
            error,
            self._owner.start_again,
        )

    @property
    def waits_for(self) -> str:
        """What the user has to do before the undo can go on, or an empty text."""
        item = _first_open(self._plan)
        if item is None:
            return ""
        if item["state"] == "in_doubt" and item.get("step_name") in self._owner.unfinished():
            return f"step {item['seq']} ({_name(item)}) still runs. Wait for its end."
        run = f"{self._owner.journal.endpoint}/v1/runs/{self._owner.run_id}"
        why = item.get("instruction") or item.get("reason") or ""
        # A decision at the gate of the write itself is for its next call, which does not come.
        decidable = item.get("gate_id") and item.get("compensation_seq")
        if item["state"] == "in_doubt" and not item.get("compensation_seq"):
            why = "Nobody knows whether this call ran. Check it, and undo it by hand if it did."
        elif item["state"] == "queued" and item["undo_spec"]["server"] != "sdk":
            why = f"Its undo is a call of the MCP server {item['undo_spec']['server']!r}."
        elif item["state"] == "queued" and not self._refusal:
            why = "This program cannot undo it. It must start in the same directory as before."
        if self._refusal and self._refusal not in why:
            why = f"{why} {self._refusal}".strip()
        if not why.endswith((".", "!", "?")):
            why += "."
        settle = (
            f'POST {run}/undo/{item["seq"]}:done with {{"outcome": "done"}} when you undid it by '
            'hand, or with "skipped" to leave it as it is'
        )
        if item["state"] == "failed":
            settle += ', or with "retry" to run its undo again'
        if decidable:
            gate = f"{self._owner.journal.endpoint}/v1/gates/{item['gate_id']}/decision"
            settle = f"Decide in the console, or with POST {gate}. Or {settle}"
        return f"step {item['seq']} ({_name(item)}) is {item['state']}. {why} {settle}."

    @property
    def summary(self) -> str:
        """What the undo did."""
        parts = []
        for state, text in (
            ("done", "undone"),
            ("skipped", "skipped"),
            ("cannot_undo", "not undone, because the policy has no undo for it"),
        ):
            names = [_name(item) for item in self._plan["items"] if item["state"] == state]
            if names:
                parts.append(f"{text}: {', '.join(names)}")
        if self._left:
            parts.append(f"still there, because this undo was not for it: {', '.join(self._left)}")
        return "; ".join(parts) or "it had no write to undo"

    def _start(self) -> Flow[None]:
        owner = self._owner
        owner.end_calls()
        # A call that ends in time is a part of the plan. Else the plan stops at it.
        give_up = time.monotonic() + _RUNNING_WAIT
        while owner.unfinished() and time.monotonic() < give_up:
            yield 0.02
        # A pass that lost the run does not undo what a later one does.
        yield from owner.take_again()
        # The plan has only what the server knows, so what this pass knows goes first.
        yield from owner.send_ends()
        yield from owner.settle_lost()
        self._plan = yield from owner.journal.request(
            "POST",
            f"/v1/runs/{owner.run_id}/undo",
            {"from_seq": 1, "acknowledge_cannot_undo": True},
        )

    def _next(self, is_async: bool) -> Flow[Work | None]:
        """Return the next compensation, or None when the undo is over or waits for the user."""
        owner = self._owner
        give_up = time.monotonic() + _GIVE_UP
        wait = 0.0
        while True:
            body = {
                "executor_id": owner.executor_id,
                "servers": ["sdk"],
                "wait_ms": int(wait * 1000),
            }
            given = yield from owner.journal.request("POST", "/v1/executors/poll", body, hold=wait)
            if given is not None:
                try:
                    return Work(given, is_async)
                except _CannotRunError as error:
                    yield from self._not_run(given, str(error))
                    return None
            plan = yield from owner.journal.request("GET", f"/v1/runs/{owner.run_id}/undo")
            if plan["items"]:  # else no write has an undo, and the answer to the request says so
                self._plan = plan
            item = _first_open(self._plan)
            if item is None:
                if owner.undo_began:
                    yield from self._find_left()
                return None
            if item["state"] == "running":  # another program runs it
                give_up = time.monotonic() + _GIVE_UP
            # A write that a decision let through just now ends soon, without running.
            soon = item["state"] == "in_doubt" and item.get("step_name") in owner.unfinished()
            if time.monotonic() > give_up or not (
                soon
                or item["state"] == "running"
                or item["state"] == "queued"
                and item.get("executor_live")
            ):
                return None
            wait = _POLL_WAIT

    def _find_left(self) -> Flow[None]:
        path = f"/v1/runs/{self._owner.run_id}?include_values=false"
        run = yield from self._owner.journal.request("GET", path)
        planned = {item["seq"] for item in self._plan["items"]}
        self._left = [
            _name(step)
            for step in run["steps"]
            if (step["effect"], step["status"]) == ("write", "completed")
            and step["kind"] != "undo"
            and step["seq"] not in planned
        ]

    def _not_run(self, work: dict[str, Any], reason: str) -> Flow[None]:
        path = f"/v1/runs/{work['run_id']}/calls/{work['seq']}:abandon"
        body = {"client_call_id": work["client_call_id"], "reason": reason}
        yield from self._owner.journal.request("POST", path, body)
        self._refusal = reason
        self._plan = yield from self._owner.journal.request(
            "GET", f"/v1/runs/{self._owner.run_id}/undo"
        )

    def _report(self, work: Work) -> Flow[None]:
        path = f"{work.path}:complete"
        body = {"client_call_id": work.client_call_id, **work.end}
        try:
            yield from self._owner.journal.request("POST", path, body)
        except JournalError as error:
            if error.status_code not in (400, 413):
                raise
            # The server does not take the result. The end counts, and not what it says.
            yield from self._owner.journal.request("POST", path, {**body, "result": None})


def _first_open(plan: dict[str, Any]) -> dict[str, Any] | None:
    """Return the item that the plan waits for."""
    for item in plan["items"]:
        if item["blocks_plan"] or item["state"] not in ("done", "skipped", "cannot_undo"):
            found: dict[str, Any] = item
            return found
    return None


def is_open(plan: dict[str, Any]) -> bool:
    """Return whether the undo of the plan is not over."""
    return _first_open(plan) is not None


def _name(item: dict[str, Any]) -> str:
    name: str = item.get("step_name") or f"{item.get('server')}/{item.get('tool')}"
    return name
