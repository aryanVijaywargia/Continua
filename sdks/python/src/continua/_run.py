"""``continua.run``: one pass of a program over a durable run.

A pass is one walk of the program through the ``with`` block. It has its own executor and
counts its own calls. When the program dies, the next pass makes the same calls again, and the
server answers each one that has a recorded result with that result. The rule for each doubt:
a write that may have run never runs again without a decision of the user.
"""

from __future__ import annotations

import hashlib
import json
import multiprocessing
import os
import threading
import time
import uuid
from collections.abc import Callable
from contextvars import ContextVar
from dataclasses import dataclass
from types import TracebackType
from typing import Any, Literal
from urllib.parse import quote

from ._connection import resolve_connection
from ._journal import Attachment, Flow, Journal, check_json, encode, logger, text_of
from ._undo import OnFailure, Undo, is_failure, is_open, undoing
from .client import _get_client_if_initialized
from .exceptions import (
    CallDeniedError,
    ContinuaError,
    GateRejectedError,
    JournalError,
    NetworkError,
    ResultNotRecordedError,
    RunBusyError,
    RunEndedError,
    StepNameError,
    ToolError,
    UndoWaitsError,
)

Effect = Literal["read", "write"]
Kind = Literal["tool", "mcp", "model"]

DEFAULT_TIMEOUT = 30.0
# How long to wait until the server sees the end of an attachment. It sees it in milliseconds,
# but after its own restart it waits 3 s for the executors to attach again.
_DETACH_WAIT = 5.0
# How long a pass whose block raised waits for a server that does not answer.
_FAILED_TIMEOUT = 5.0
# How long the server holds one claim of a decision.
_CLAIM_WAIT = 25.0

# Tells the processes that this one starts that a run is active here.
_ACTIVE_RUN = "CONTINUA_ACTIVE_RUN"

_ENDED = ("completed", "failed", "cancelled")
# What a nested call has between the key of its outer call and its own name.
_NESTED = " > "

# The key of a call, and the path and the body of the request that ends it.
End = tuple[str, str, dict[str, Any]]

_current_pass: ContextVar[Pass | None] = ContextVar("continua_current_pass", default=None)
# The call whose tool runs now: the calls that it makes are nested in it.
_current_call: ContextVar[Call | None] = ContextVar("continua_current_call", default=None)

_lock = threading.Lock()
# The runs that a pass of this process works on, each with its name and key.
_active: dict[str, tuple[str, str]] = {}
# What _ACTIVE_RUN was before the first of them.
_active_before: str | None = None
# Whether this process said already that it knows of no run.
_warned = False


def run(
    name: str,
    key: str,
    *,
    endpoint: str | None = None,
    project: str | None = None,
    token: str | None = None,
    timeout: float = DEFAULT_TIMEOUT,
    on_failure: OnFailure | None = None,
) -> RunContext:
    """Make the ``@continua.tool`` calls in a ``with`` or ``async with`` block durable.

    The same name and key are the same run. When the program dies in the block, run it again
    with the same key: each call that has a recorded result returns it and does not run.

        with continua.run("refund-agent", key=ticket_id):
            order = find_order(ticket_id)
            refund(order["id"], order["amount"])

    The run ends as completed when the block ends. When the block raises, the run stays open,
    so the same key goes on with it. With ``on_failure="undo"``, the writes of the run are undone
    instead, the last one first, and the run ends as failed. The policy in Continua says how to
    undo each tool.

    Under ``continua run``, the environment variable CONTINUA_RUN_ID names the run: the block
    joins it, and ``name`` and ``key`` do not choose the run. ``continua run`` ends it.

    Args:
        name: The name of the agent or program
        key: What the run is about, such as a ticket id. The same key is the same run
        endpoint: Server URL. Defaults to that of ``Continua.init()``, else to
            CONTINUA_ENDPOINT, else to http://localhost:8080
        project: Project name. Defaults to that of ``Continua.init()``, else to
            CONTINUA_PROJECT
        token: Bearer token. Defaults to that of ``Continua.init()``, else to
            CONTINUA_AUTH_TOKEN
        timeout: Seconds that a call waits for a server that does not answer. Then it raises
            NetworkError, and the tool does not run
        on_failure: "undo" to undo the writes of the run when the block raises an exception.
            Ctrl+C, a cancellation, an exit and an error of the connection to Continua are no
            failure: the run stays open

    Raises:
        NetworkError: The server does not answer. No tool runs without the journal
        RunEndedError: The run with this name and key ended
        RunBusyError: Another pass works on the run, or the run has another name or key
        UndoWaitsError: The undo of the run began before, and waits for you
    """
    if not name or not key:
        raise ValueError("continua.run needs a name and a key that are not empty")
    if on_failure not in (None, "undo"):
        raise ValueError(f'on_failure is "undo" or None, not {on_failure!r}')
    return RunContext(name, key, endpoint, project, token, timeout, on_failure)


class RunContext:
    """The context manager of ``continua.run``, for ``with`` and ``async with``."""

    def __init__(
        self,
        name: str,
        key: str,
        endpoint: str | None,
        project: str | None,
        token: str | None,
        timeout: float,
        on_failure: OnFailure | None,
    ) -> None:
        self.name = name
        self.key = key
        self._undoes = on_failure == "undo"
        client = _get_client_if_initialized()
        if client is not None and endpoint is None and project is None and token is None:
            self._endpoint, self._headers = client.endpoint, client.headers
        else:
            self._endpoint, self._headers = resolve_connection(endpoint, project, token)
        self._timeout = timeout
        self._pass: Pass | None = None
        self._outer: Pass | None = None
        self._outer_undoing = False

    @property
    def run_id(self) -> str:
        """The id of the run. It is known in the block."""
        return self._entered().run_id

    @property
    def executor_id(self) -> str:
        """The id of the executor of this pass: ``GET /v1/executors/{id}`` shows it."""
        return self._entered().executor_id

    def _entered(self) -> Pass:
        if self._pass is None:
            raise ContinuaError("The run is known after the start of the block")
        return self._pass

    def _new_pass(self) -> Pass:
        journal = Journal(self._endpoint, self._headers, self._timeout)
        return Pass(self.name, self.key, journal, self._undoes)

    def _started(self, started: Pass) -> RunContext:
        self._pass = started
        self._outer = _current_pass.get()
        _current_pass.set(started)
        # A block in a tool that undoes a write has steps of its own.
        self._outer_undoing = undoing.get()
        undoing.set(False)
        return self

    def _closing(self) -> Pass:
        # Not reset(token): the block of an async generator can end in another context.
        _current_pass.set(self._outer)
        undoing.set(self._outer_undoing)
        return self._entered()

    def __enter__(self) -> RunContext:
        started = self._new_pass()
        try:
            started.journal.drive(started.open())
            if started.undo_began:
                undo = Undo(started)
                undo.go_on()
                started.journal.drive(started.close(failed=True, undo=undo))
                raise started.undone(undo)
        except BaseException:
            started.leave()
            raise
        return self._started(started)

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        error: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        closing = self._closing()
        if closing.forked:
            return  # the run belongs to the parent process, which goes on with it
        try:
            undo = None
            if self._undoes and is_failure(error, closing.run_id):
                undo = Undo(closing)
                undo.run()
            closing.journal.drive(closing.close(failed=error is not None, undo=undo))
        finally:
            closing.leave()

    async def __aenter__(self) -> RunContext:
        started = self._new_pass()
        try:
            await started.journal.adrive(started.open())
            if started.undo_began:
                undo = Undo(started)
                await undo.ago_on()
                await started.journal.adrive(started.close(failed=True, undo=undo))
                raise started.undone(undo)
        except BaseException:
            started.leave()
            raise
        return self._started(started)

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        error: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        closing = self._closing()
        if closing.forked:
            return  # the run belongs to the parent process, which goes on with it
        try:
            undo = None
            if self._undoes and is_failure(error, closing.run_id):
                undo = Undo(closing)
                await undo.arun()
            await closing.journal.adrive(closing.close(failed=error is not None, undo=undo))
        finally:
            closing.leave()


class Pass:
    """One walk of the program through the block, with an executor of its own."""

    def __init__(self, name: str, key: str, journal: Journal, undoes: bool) -> None:
        self.name = name
        self.key = key
        self.journal = journal
        self.run_id = ""
        self.trace_id = ""
        self._status = ""
        self._undoes = undoes
        # Whether an undo of the run began in an earlier pass, or in the console. Then this pass
        # goes on with the undo, and the program does not run.
        self.undo_began = False
        # The server tells passes apart by the ids, so each pass has new ones.
        self.pass_id = str(uuid.uuid4())
        self.executor_id = str(uuid.uuid4())
        self._pid = os.getpid()
        self._launched = False
        self._attachment: Attachment | None = None
        self._active = False
        self.closed = False
        self._lock = threading.Lock()
        # For each step name: the function and the object of its calls, and their number.
        self._steps: dict[str, tuple[Callable[..., Any], object]] = {}
        self._counts: dict[str, int] = {}
        # The calls of tools that have not ended, by step name.
        self._running: dict[str, Call] = {}
        # The calls of models that have not ended.
        self._models: set[Call] = set()
        # The steps that the calls of this pass got.
        self._seqs: set[int] = set()
        # For each step that a call of this pass met: the hash of the arguments of the first one.
        self._met: dict[int, str] = {}
        # The numbers that the next call with the same step name and arguments gets: those of reads
        # that raised or broke off, and of calls that the program gave up before they ran. A call
        # with other arguments gets a number of its own, as it does in a resume where the call
        # before it runs.
        self._again: dict[tuple[str, str], list[int]] = {}
        # The begins that got no answer, with the step names of the calls. None of these ran.
        self._lost: list[tuple[str, dict[str, Any]]] = []
        # The ends of calls that the server does not have yet, or has as delivered.
        self._unsent: list[End] = []

    def open(self) -> Flow[None]:
        """Find the run, or make it, and attach this pass to it."""
        launched = os.environ.get("CONTINUA_RUN_ID")
        if launched:
            self._launched = True
            try:
                run = yield from self.journal.request("GET", f"/v1/runs/{quote(launched, safe='')}")
            except JournalError as error:
                raise JournalError(
                    f"CONTINUA_RUN_ID names the run {launched}: {error}",
                    error.code,
                    error.status_code,
                ) from error
        else:
            run = yield from self.journal.request(
                "POST", "/v1/runs", {"origin": "sdk", "name": self.name, "run_key": self.key}
            )
        self.run_id, self.trace_id = run["id"], run["trace_id"]
        yield from self._admit(run)
        self._reserve()
        executor = {
            "executor_id": self.executor_id,
            "kind": "sdk",
            "cwd": os.getcwd(),
            "pid_chain": [],
            "run_id": self.run_id,
            "client_info": {"name": self.name, "key": self.key},
        }
        if (yield from self._take_run(executor)) or self._undoes:
            # The pass before can have ended or undone the run in the meantime.
            run = yield from self.journal.request("GET", f"/v1/runs/{self.run_id}")
            yield from self._admit(run)
        self._attachment = Attachment(self.journal, executor)
        self._attachment.start()
        give_up = time.monotonic() + self.journal.timeout
        while not self._attachment.attached.is_set():
            if self._attachment.taken:
                raise self._busy()
            if time.monotonic() > give_up:
                raise NetworkError(f"No attachment to Continua at {self.journal.endpoint}")
            yield 0.005

    def _admit(self, run: dict[str, Any]) -> Flow[None]:
        """Refuse a run that ended, unless its undo is not over."""
        self._status = run["status"]
        ended = self._status in _ENDED
        if not self._undoes and not ended:
            return
        plan = yield from self.journal.request("GET", f"/v1/runs/{self.run_id}/undo")
        undone = bool(plan["items"])
        # A run with an undone step does not go on: its later calls would get the recorded
        # result of what is not there any more.
        self.undo_began = self._undoes and (is_open(plan) or undone and not ended)
        if ended and not self.undo_began:
            raise self._ended(self._status, undone)

    def _reserve(self) -> None:
        global _active_before
        with _lock:
            holder = _active.get(self.run_id)
            if holder == (self.name, self.key):
                raise RunBusyError(
                    f"This process works on the run {self.run_id} already. A second pass of "
                    f"continua.run({self.name!r}, key={self.key!r}) starts after the first one.",
                    self.run_id,
                )
            if holder is not None:
                raise self._other_key(f"continua.run({holder[0]!r}, key={holder[1]!r}) uses it")
            if not _active:
                _active_before = os.environ.get(_ACTIVE_RUN)
                os.environ[_ACTIVE_RUN] = self.run_id
            _active[self.run_id] = (self.name, self.key)
            self._active = True

    def _take_run(self, executor: dict[str, Any]) -> Flow[bool]:
        """Register the executor. The server gives the run to one pass at a time.

        It refuses the run while the pass before is alive, or can still come back after a
        restart of the server. A pass that loses the run to a later one runs no tool any more:
        the server checks that in each begin and claim. Return whether another pass had it.
        """
        give_up = time.monotonic() + _DETACH_WAIT
        waited = False
        while True:
            try:
                yield from self.journal.request("POST", "/v1/executors", executor)
                return waited
            except JournalError as error:
                if error.code != "run_busy" or time.monotonic() > give_up:
                    raise self.refused(error) from error
            waited = True
            yield 0.02

    def _busy(self) -> RunBusyError:
        return RunBusyError(
            f"Another process works on the run {self.run_id} ({self.name!r}, key {self.key!r}). "
            "Stop it, or wait until it ends.",
            self.run_id,
        )

    def _other_key(self, why: str) -> RunBusyError:
        # The steps of two keys in one run would get each other's results.
        return RunBusyError(
            f"continua.run({self.name!r}, key={self.key!r}) cannot use the run {self.run_id}: "
            f"{why}. One run has one name and one key. Start `continua run` once for each key, "
            "or start the program without it.",
            self.run_id,
        )

    def _executor(self, executor_id: str) -> Flow[dict[str, Any]]:
        path = f"/v1/executors/{quote(executor_id, safe='')}"
        executor: dict[str, Any] = yield from self.journal.request("GET", path)
        return executor

    @property
    def start_again(self) -> str:
        """How the user makes the next pass of the run."""
        if self._launched:  # `continua run` starts another run each time
            return f"start the program again in this run: CONTINUA_RUN_ID={self.run_id} COMMAND"
        return "start the program again with the same key"

    def _ended(self, status: str, undone: bool = False) -> RunEndedError:
        message = f"The run {self.run_id} ({self.name!r}, key {self.key!r}) ended"
        if status in _ENDED:  # a refusal of the server does not say how the run ended
            message += f" as {status}"
        if self._launched:
            message += ". `continua run` starts a new run each time: start the program again."
        else:
            message += ", and a run that ended does not open again. Use a new key for new work."
        if undone:
            message += " Steps of this run were undone, so do not go on from it with a fork."
        elif status in ("failed", "cancelled"):
            message += (
                " To go on from the recorded steps, fork the run: "
                f"continua run --fork {self.run_id} -- COMMAND"
            )
        return RunEndedError(message, self.run_id, status)

    def refused(self, error: JournalError) -> ContinuaError:
        """Return the error that says what a refusal of the server means for the pass."""
        if error.code == "run_ended":
            return self._ended("ended")
        if error.code in ("run_busy", "run_taken"):
            return self._busy()
        if error.code == "run_has_other_key":
            return self._other_key(str(error))
        return error

    @property
    def forked(self) -> bool:
        """Whether this process is a fork of the one that has the block."""
        return os.getpid() != self._pid

    def undone(self, undo: Undo) -> ContinuaError:
        """Return the error of a block that does not run, because an undo of the run began."""
        run = f"the run {self.run_id} ({self.name!r}, key {self.key!r})"
        if undo.waits_for:
            return UndoWaitsError(
                f"The undo of {run} waits for you: {undo.waits_for} Then {self.start_again}: it "
                "goes on with the undo.",
                self.run_id,
            )
        return RunEndedError(
            f"This pass ended the undo of {run} ({undo.summary}), so the program did not run. "
            "Use a new key for new work.",
            self.run_id,
            self._status,
        )

    def end_calls(self) -> None:
        """Refuse new calls, and end the answers that the program does not read to their end."""
        self.closed = True
        with self._lock:
            models = list(self._models)
        for call in models:
            call.close(ContinuaError("The block of the run ended"))

    def unfinished(self) -> set[str]:
        """Return the step names of the calls that run now, without those that wait at a gate."""
        with self._lock:
            return {step for step, call in self._running.items() if not call.waits}

    def close(self, failed: bool, undo: Undo | None = None) -> Flow[None]:
        """End the pass. End the run too when the block did not raise, or when it is undone."""
        assert self._attachment is not None
        self.end_calls()
        if failed:
            self.journal.timeout = min(self.journal.timeout, _FAILED_TIMEOUT)
        with self._lock:
            running = sorted(self._running)
        try:
            yield from self.send_ends()
            if not failed:
                # A pass that lost the run while the server was away does not end it.
                yield from self.take_again()
            if undo is not None:
                # While this pass still has the run: the next one could make writes in it.
                yield from self._end_undo(undo)
            yield from self._detach()
            if failed and undo is None:
                logger.info(
                    "Continua: the run %s stays open. Use the same key to go on with it.",
                    self.run_id,
                )
            elif running and not failed:
                raise ContinuaError(
                    f"The block of the run {self.run_id} ended while these calls still run: "
                    f"{', '.join(running)}. Await them in the block. The run stays open."
                )
            elif not failed and not self._launched:
                yield from self.journal.request(
                    "POST", f"/v1/runs/{self.run_id}/finish", {"status": "completed"}
                )
        except ContinuaError as error:
            if not failed:
                raise self.refused(error) if isinstance(error, JournalError) else error
            # The error of the block goes on. The server sees the end of the pass by itself.
            logger.warning("Continua: the pass did not end cleanly: %s", error)

    def _end_undo(self, undo: Undo) -> Flow[None]:
        """End the run as failed when its undo is over. Else the next pass goes on with it."""
        if undo.broke_off:
            return
        if undo.waits_for:
            if not self.undo_began:  # else the program gets it as an error
                logger.warning(
                    "Continua: the undo of the run %s waits for you: %s Then %s: it goes on with "
                    "the undo.",
                    self.run_id,
                    undo.waits_for,
                    self.start_again,
                )
            return
        if self._status not in _ENDED:
            self._status = "failed"
            why = "An undo of the run began" if self.undo_began else "The program failed"
            if not self._launched:
                try:
                    yield from self.journal.request(
                        "POST",
                        f"/v1/runs/{self.run_id}/finish",
                        {"status": "failed", "error": f"{why}: {undo.summary}."},
                    )
                except JournalError as error:
                    if error.code != "run_ended":  # the user cancelled it
                        raise
        logger.warning("Continua: the undo of the run %s is over: %s.", self.run_id, undo.summary)

    def take_again(self) -> Flow[None]:
        """Check that no later pass took the run while the server was away."""
        assert self._attachment is not None
        yield from self._take_run(self._attachment.executor)

    def _detach(self) -> Flow[None]:
        """End the attachment and wait until the server confirms it.

        After that the server gives the recorded results to the next pass, also to one that
        starts at once.
        """
        assert self._attachment is not None
        self._attachment.end()
        give_up = time.monotonic() + _DETACH_WAIT
        while (yield from self._executor(self.executor_id))["attached"]:
            if time.monotonic() > give_up:
                raise ContinuaError("The server did not confirm the end of the attachment")
            yield 0.005
        for _, begin in self._lost:
            yield from self.journal.request(
                "POST",
                "/v1/calls:withdraw",
                {"executor_id": self.executor_id, "client_call_id": begin["client_call_id"]},
            )

    def leave(self) -> None:
        """Free what the pass has in this process."""
        if self._attachment is not None:
            self._attachment.end()
        if not self._running:  # a call that still runs sends its end later
            self.journal.close()
        if self._active:
            with _lock:
                del _active[self.run_id]
                self._active = False
                if not _active:
                    if _active_before is None:
                        os.environ.pop(_ACTIVE_RUN, None)
                    else:
                        os.environ[_ACTIVE_RUN] = _active_before

    def send_ends(self) -> Flow[None]:
        """Send the ends of calls that the server does not have yet, the oldest first.

        An end that the server cannot take now stays, and the error goes to the caller: a call
        that ran without its end in the journal would run again.
        """
        while self._unsent:
            end = self._unsent[0]
            try:
                yield from self.send_end(end)
            except JournalError as error:
                if not self.journal.is_final(error):
                    raise
                logger.warning("Continua: the end of %s is not in the journal: %s", end[0], error)
            with self._lock:
                if end in self._unsent:  # another call can have sent it too
                    self._unsent.remove(end)

    def send_end(self, end: End) -> Flow[dict[str, Any]]:
        """Send the end of a call. When the server takes no such result, send the reason."""
        key, path, body = end
        try:
            step: dict[str, Any] = yield from self.journal.request("POST", path, body)
        except JournalError as error:
            if error.status_code not in (400, 413) or "result" not in body:
                raise
            logger.warning("Continua: the result of %s is not kept: %s", key, error)
            reason = f"The call ran, but its result is not kept: {error}"
            body = {name: body[name] for name in ("client_call_id", "undelivered")}
            step = yield from self.journal.request("POST", path, {**body, "error": reason})
        return step

    def settle_lost(self, step: str | None = None) -> Flow[bool]:
        """Give back what the server answered to the begins whose answer did not arrive.

        Such an answer can be a recorded result. For the server the program has it then, and the
        next equal call would run. The begin gets the same answer again, so this pass sees it.
        With ``step``, settle only the begins of that step name. Return whether one was settled.
        """
        settled = False
        for lost in list(self._lost):
            lost_step, begin = lost
            if step is not None and lost_step != step:
                continue
            try:
                answer = yield from self.journal.request(
                    "POST", f"/v1/runs/{self.run_id}/calls:begin", begin
                )
                if answer["action"] == "wait":
                    # Nothing is used up, unless a claim of the call still comes. But the decision
                    # is for this call, and not for a later one with other arguments.
                    self.met_first(answer["seq"], begin["args"])
                    continue
                path = f"/v1/runs/{self.run_id}/calls/{answer['seq']}"
                if answer["action"] == "execute":
                    body = {"client_call_id": begin["client_call_id"]}
                    yield from self.journal.request("POST", f"{path}:abandon", body)
                else:
                    yield from self.give_back(path, begin["client_call_id"])
            except JournalError as error:
                if not self.journal.is_final(error):
                    raise
                logger.debug("Continua: a lost call is not settled: %s", error)
                continue  # the end of the pass withdraws it
            settled = True
            with self._lock:
                if lost in self._lost:
                    self._lost.remove(lost)
        return settled

    def give_back(self, path: str, client_call_id: str) -> Flow[None]:
        try:
            yield from self.journal.request("POST", *_not_received(path, client_call_id))
        except JournalError as error:
            if not self.journal.is_final(error):
                raise
            # The call was denied for the step of another call, so it used nothing up.
            logger.debug("Continua: a call had no outcome to give back: %s", error)

    def start(
        self,
        function: Callable[..., Any],
        owner: object,
        tool: str,
        step: str,
        effect: Effect,
        arguments: dict[str, Any],
    ) -> Call:
        """Count a call. Refuse one that a later pass could not tell from another call.

        The step name of a nested call starts with the key of the outer call. So the calls of
        one level never move the numbers of another: a resume does not make the nested calls of
        a tool that has a recorded result.
        """
        if _NESTED in step:
            raise StepNameError(
                f"The step name {step!r} contains {_NESTED!r}, which marks a tool that another "
                "tool calls. This call did not run. Give the step another name."
            )
        outer, step = self._level(step, effect)
        self._check_open(step)
        with self._lock:
            known, known_owner = self._steps.setdefault(step, (function, owner))
            if known is not function:
                raise StepNameError(
                    f"Two tools of this run have the step name {step!r}: {known.__module__}."
                    f"{known.__qualname__} and {function.__module__}.{function.__qualname__}. "
                    "Give one of them another name: @continua.tool(name=...)"
                )
            if known_owner is not owner:
                raise StepNameError(
                    f"The step {step!r} is a method, and this run called it on another object "
                    "before. The journal does not record the object. Give the steps names that "
                    'tell the objects apart: @continua.tool(step="...{argument}")'
                )
            if step in self._running:
                raise StepNameError(
                    f"Two calls with the step name {step!r} run at the same time, so a resume "
                    "could not tell which is which. This call did not run. Give each its own "
                    'name from an argument: @continua.tool(step="...{argument}")'
                )
            call = Call(self, outer, "tool", None, tool, step, effect, arguments)
            self._running[step] = call
            self._number(call)
            return call

    def start_mcp(self, server: str, tool: str, arguments: dict[str, Any]) -> Call:
        """Count a call of an MCP tool.

        The call has no step name, so the server makes its key as it does for `continua mcp wrap`:
        from the names and the arguments. Two calls with the same names and arguments are equal,
        so it does not matter which of them gets which result. A nested call has a step name all
        the same, for the reason that ``start`` gives.
        """
        outer, step = self._level(f"{server}/{tool}:{hash_of(_canonical(arguments))[:16]}", "write")
        self._check_open(step)
        with self._lock:
            if step in self._running:
                raise StepNameError(
                    f"An equal call of {server}/{tool} runs already, so this one can be a repeat "
                    "of it. This call did not run. Make it again when the first one has its result."
                )
            call = Call(self, outer, "mcp", server, tool, step, "write", arguments)
            self._running[step] = call
            self._number(call)
            return call

    def start_model(self, provider: str, tool: str, arguments: dict[str, Any]) -> Call:
        """Count a call of a model, whose key the server makes as in ``start_mcp``.

        It is a read, so equal calls can run at the same time: each answer fits each of them.
        """
        name = f"{provider}/{tool}:{hash_of(_canonical(arguments))[:16]}"
        outer, step = self._level(name, "read")
        self._check_open(step)
        with self._lock:
            call = Call(self, outer, "model", provider, tool, step, "read", arguments)
            self._number(call)
            self._models.add(call)
            return call

    def _level(self, step: str, effect: Effect) -> tuple[Call | None, str]:
        """Return the call whose tool makes this one, or None, and the step name of this one."""
        outer = _current_call.get()
        if outer is None or outer.owner is not self:
            return None, step
        if effect == "write" and outer.effect == "read":
            raise ContinuaError(
                f"The read {outer.step!r} called the write {step!r}, which did not run. A read "
                "can run again at any time, and a write must not run twice. If the outer tool "
                'changes something, give it effect="write". If the inner one is a @continua.tool '
                'that changes nothing, give it effect="read". A call of an MCP tool is always a '
                "write."
            )
        return outer, f"{outer.numbered}{_NESTED}{step}"

    def _check_open(self, step: str) -> None:
        if self.forked:
            raise ContinuaError(
                f"The run {self.run_id} belongs to the process {self._pid}, which forked this "
                f"one. {step!r} did not run: call tools in the process of the block."
            )
        if self.closed:
            raise ContinuaError(f"The block of the run {self.run_id} ended. {step!r} did not run.")

    def _number(self, call: Call) -> None:
        """Give the call its number. The caller holds the lock."""
        again = self._again.get((call.step, call.arguments_hash))
        if again:
            number = min(again)
            again.remove(number)
            call.count(number)
        else:
            self._counts[call.step] = self._counts.get(call.step, 0) + 1
            call.count(self._counts[call.step])

    def is_new(self, seq: int) -> bool:
        """Return whether no call of this pass got the step before."""
        with self._lock:
            new = seq not in self._seqs
            self._seqs.add(seq)
            return new

    def met_first(self, seq: int, arguments: dict[str, Any]) -> bool:
        """Return whether the first call of the pass that met the step had these arguments."""
        met = hash_of(arguments)
        with self._lock:
            return self._met.setdefault(seq, met) == met

    def end(
        self,
        call: Call,
        end: Literal["counts", "again", "gone"],
        *,
        runs_again: bool,
        give_back: End | None,
        lost: dict[str, Any] | None,
        unsent: list[End],
    ) -> None:
        """Account for a call that ended.

        A call that runs ``again``, or for the first time, when the program makes it again keeps
        its number for that. A call is ``gone`` when it got a step that this pass counted, or
        none. A resume does not make it, so the next call gets its number.
        """
        with self._lock:
            self._running.pop(call.step, None)
            self._models.discard(call)
            if end != "counts" and call.is_new:
                self._seqs.discard(call.seq)  # a later call that gets the step counts
            if end == "gone" and call.occurrence == self._counts[call.step]:
                self._counts[call.step] -= 1
            elif end != "counts":
                key = (call.step, call.arguments_hash)
                self._again.setdefault(key, []).append(call.occurrence)
            if lost is not None:
                self._lost.append((call.step, lost))
            self._unsent.extend(unsent)
            # A write that runs again makes its nested calls again. Then they get the outcomes that
            # they had, and do not run twice.
            call.runs_again = runs_again
            if runs_again:
                self._unsent.extend(call.inner)
            call.inner = []
            if give_back is not None and call.outer is not None:
                if call.outer.runs_again is None:
                    call.outer.inner.append(give_back)
                elif call.outer.runs_again:  # the call ended after the outer one, in its own task
                    self._unsent.append(give_back)


def hash_of(arguments: dict[str, Any]) -> str:
    return hashlib.sha256(json.dumps(arguments, sort_keys=True).encode()).hexdigest()


def _canonical(value: Any) -> Any:
    """Write 1.0 as 1, as the server does before it hashes the arguments."""
    if isinstance(value, float) and value.is_integer():
        return int(value)
    if isinstance(value, dict):
        return {key: _canonical(item) for key, item in value.items()}
    if isinstance(value, list):
        return [_canonical(item) for item in value]
    return value


def _not_received(path: str, client_call_id: str) -> tuple[str, dict[str, Any]]:
    """Return the request that says that the program did not get the recorded outcome of a call.

    The next equal call of the pass gets it then, and does not run. The request does not change
    an outcome, and it gives none to a step without one.
    """
    return f"{path}:complete", {
        "client_call_id": client_call_id,
        "error": "The program did not get the answer.",
        "outcome_unknown": True,
        "undelivered": True,
    }


@dataclass(frozen=True)
class Execute:
    """The tool runs, with ``edited`` arguments when a user changed them at a gate."""

    edited: dict[str, Any] | None


@dataclass(frozen=True)
class Recorded:
    """The tool does not run: this is its recorded result.

    ``edited`` is true when it ran with arguments that a user changed at a gate.
    """

    value: Any
    edited: bool = False


@dataclass(frozen=True)
class Failed:
    """The tool does not run: this is why the recorded call has no result."""

    reason: str


class Call:
    """One call of a tool. As a context manager, it accounts for a call that breaks off."""

    def __init__(
        self,
        owner: Pass,
        outer: Call | None,
        kind: Kind,
        server: str | None,
        tool: str,
        step: str,
        effect: Effect,
        arguments: dict[str, Any],
    ) -> None:
        self.step = step
        self.client_call_id = str(uuid.uuid4())
        self.owner = owner
        self.outer = outer
        self._before: Call | None = None
        # What to send when the tool runs again: it gives the outcomes of the nested calls back.
        self.inner: list[End] = []
        # Whether the tool runs again. None until the call ended.
        self.runs_again: bool | None = None
        self._kind = kind
        self._server = server
        self._tool = tool
        self.effect: Effect = effect
        self._arguments = arguments
        self.arguments_hash = hash_of(arguments)
        self._path = ""
        self._begin: dict[str, Any] | None = None
        self._answered = False
        self.seq = 0
        # Whether no call of this pass got the step before.
        self.is_new = False
        # Whether the call waits for a decision of the user.
        self.waits = False
        self._executes = False
        # True from the moment when the function can have run.
        self.started = False
        # Whether the call ended without a result and without an exception.
        self._refused = False
        # True when the program has the outcome, or gave the call up.
        self.over = False
        # What to send when the call ended, and what the caller gets then.
        self._end: End | None = None
        self._value: Any = None
        self._error: Exception | None = None

    def count(self, occurrence: int) -> None:
        """Set the number of the call."""
        self.occurrence = occurrence
        # The key that the nested calls get. For a write it is the key of its step. A read that
        # runs again can have another step, so there it is the key as this pass counts it, and
        # the read finds the calls that it made before.
        self.numbered = self._key = f"{self.step}#{occurrence}"

    def __enter__(self) -> Call:
        self._before = _current_call.get()
        _current_call.set(self)
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        error: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        _current_call.set(self._before)
        self.close(error)

    def close(self, error: BaseException | None = None, later: bool = False) -> None:
        """Account for the end of the call. ``error`` is what broke it off, if anything.

        With ``later``, the next request to the server brings the outcome, which nobody sent yet.
        """
        if self.over:
            return
        self.over = True
        if self._executes and self._end is None:
            # An interrupt or a cancellation broke the call off.
            if self.started:
                self._unknown(f"The call was broken off: {type(error).__name__}")
            else:
                self._abandon()
        # Whether the program gets the outcome. It does not when it cancels the call while the
        # outcome is on the way to the server, or while the answer of the server is on its way
        # back. Then the next equal call gets it, and does not run.
        delivered = error is None or error is self._error
        unsent = [] if delivered else self._undelivered()
        if later and self._end is not None:
            unsent = [self._end]
        abandoned = self._end is not None and self._end[1].endswith(":abandon")
        unknown = self._end is not None and "outcome_unknown" in self._end[2]
        broken_read = (
            self.effect == "read"
            and self._executes
            and (abandoned or self._refused or bool(self._error))
        )
        has_outcome = self._answered and not (abandoned or unknown or broken_read)
        if delivered and has_outcome and not isinstance(self._error, CallDeniedError):
            give_back = (self._key, *_not_received(self._path, self.client_call_id))
        else:
            give_back = None
        # An approved write that did not run has a step that this pass counted, or an earlier one.
        again = broken_read or not self._path or abandoned and self.is_new
        self.owner.end(
            self,
            "again" if again else "counts" if self.is_new else "gone",
            runs_again=unknown,  # when a user approves it
            give_back=give_back,
            lost=None if self._answered else self._begin,
            unsent=unsent,
        )

    def _undelivered(self) -> list[End]:
        """Return what the server has to know about a call whose outcome the program lacks."""
        if self._end is not None:
            key, path, body = self._end
            return [(key, path, {**body, "undelivered": True} if "undelivered" in body else body)]
        if self._answered:
            return [(self._key, *_not_received(self._path, self.client_call_id))]
        return []

    def begin(self) -> Flow[Execute | Recorded | Failed]:
        """Journal the call, and return what to do with it. A gate blocks until its decision."""
        journal, run_id = self.owner.journal, self.owner.run_id
        body = {
            "client_call_id": self.client_call_id,
            "executor_id": self.owner.executor_id,
            "pass_id": self.owner.pass_id,
            "occurrence": self.occurrence,
            "kind": self._kind,
            "tool": self._tool,
            "args": self._arguments,
            "effect_hint": self.effect,
        }
        if self._server is not None:
            body["server"] = self._server
        if self._kind == "tool" or self.outer is not None:
            body["step_name"] = self.step
        try:
            # An unknown outcome holds up the calls after it, so it goes first.
            yield from self.owner.send_ends()
            yield from self.owner.settle_lost()
            self._begin = body
            answer = yield from journal.request("POST", f"/v1/runs/{run_id}/calls:begin", body)
            # The claim of a call that the program cancelled can arrive late, and take the decision
            # just before this begin. Then this call is that one again.
            while answer["action"] in ("execute", "deny") and (
                yield from self.owner.settle_lost(self.step)
            ):
                if answer["action"] == "execute":
                    path = f"/v1/runs/{run_id}/calls/{answer['seq']}:abandon"
                    yield from journal.request(
                        "POST", path, {"client_call_id": self.client_call_id}
                    )
                self.client_call_id = str(uuid.uuid4())
                self._begin = body = {**body, "client_call_id": self.client_call_id}
                answer = yield from journal.request("POST", f"/v1/runs/{run_id}/calls:begin", body)
            self._key = answer["step_key"]
            self._path = f"/v1/runs/{run_id}/calls/{answer['seq']}"
            first = self.owner.met_first(answer["seq"], self._arguments)
            if answer["action"] == "wait":
                gate = answer["gate"]
                if gate["kind"] == "in_doubt" and (yield from self._differs(gate.get("input"))):
                    # The first call of the pass that meets a step in doubt is its call, also when
                    # a resume has other arguments than the pass before. A later one with arguments
                    # that are neither those of the first one nor of the step is another call.
                    if not first:
                        raise self._not_this_call()
                    logger.warning(
                        "Continua: %s had other arguments than it has now. The console shows them, "
                        "and an approval runs it with those.",
                        self._key,
                    )
                self.waits = True
                answer = yield from self._decision(gate)
                self.waits = False
            if answer["action"] == "deny" and answer.get("recorded") and self._kind != "mcp":
                answer = {**answer, "gate": (yield from self._recorded_gate(answer["seq"]))}
        except NetworkError as error:
            raise NetworkError(
                f"{error.message}. {self._key} did not run", error.retry_count, error
            ) from error
        except JournalError as error:
            raise self.owner.refused(error) from error
        self._answered = True
        self.seq = answer["seq"]
        self.is_new = self.owner.is_new(self.seq)
        # A rule of the policy can say another effect than the tool. It decides what a call that
        # breaks off reports: a write may have run, and only a read simply runs again.
        self.effect = answer.get("effect", self.effect)
        if answer["action"] == "execute":
            self._executes = True
            if self.owner.closed:
                # The undo of the block that raised, or the next pass, does not know of this call.
                self._abandon()
                assert self._end is not None
                self._error = ContinuaError(
                    f"The block of the run {run_id} ended. {self._key} did not run."
                )
                yield from self.owner.send_end(self._end)
                raise self._error
            if self.effect == "write":
                self.numbered = self._key
            effective = answer["effective_args"]
            # Not ==: for Python, true and 1 are equal.
            if hash_of(effective) == self.arguments_hash:
                return Execute(None)
            logger.warning(
                "Continua: %s runs with other arguments than the program gave it: a person edited "
                "them in Continua.",
                self._key,
            )
            return Execute(effective)
        if answer["action"] == "replay":
            return Recorded(self._recorded(answer), bool(answer.get("args_edited")))
        if answer.get("recorded") and self._kind == "mcp":
            return Failed(answer["reason"])
        gate = answer.get("gate")
        if gate is not None and gate["status"] == "rejected":
            self._error = GateRejectedError(
                self._key, answer["reason"], gate["id"], gate["decision"].get("comment")
            )
        else:
            self._error = CallDeniedError(self._key, answer["reason"])
        raise self._error

    def _recorded_gate(self, seq: int) -> Flow[dict[str, Any] | None]:
        """Return the gate that denied the call in an earlier pass, or in the run of the fork.

        The recorded denial has only its reason. The call must raise the same error as before,
        because the program can handle a rejection and go on.
        """
        journal, run_id = self.owner.journal, self.owner.run_id
        try:
            while True:
                step = yield from journal.request("GET", f"/v1/runs/{run_id}/steps/{seq}")
                if "gate_id" in step:
                    gate: dict[str, Any] = yield from journal.request(
                        "GET", f"/v1/gates/{step['gate_id']}"
                    )
                    return gate
                if "source" not in step:
                    return None
                run_id, seq = step["source"]["run_id"], step["source"]["seq"]
        except JournalError as error:
            # The source of a fork can be deleted.
            logger.debug("Continua: the gate of %s could not be read: %s", self._key, error)
            return None

    def _differs(self, before: dict[str, Any] | None) -> Flow[bool]:
        """Return whether the call has other arguments than the step. ``before`` names those."""
        if before is None:
            return False
        if "value" in before:
            return bool(before["value"] != self._arguments)
        # A large value comes without its text.
        value = yield from self.owner.journal.request("GET", f"/v1/payloads/{before['sha256']}")
        return bool(value != self._arguments)

    def _not_this_call(self) -> CallDeniedError:
        """Refuse to wait for the decision on another call of the pass.

        The decision would give this call the result of that one, and this one would never run.
        """
        self._answered = True
        self._error = CallDeniedError(
            self._key,
            "an earlier call with this step name and other arguments may have run, and its result "
            "was lost. This call did not run. Make the earlier call again, which waits for your "
            "decision, and then this one. Calls with step names of their own do not hold each "
            'other up: @continua.tool(step="...{argument}")',
        )
        return self._error

    def _decision(self, gate: dict[str, Any]) -> Flow[dict[str, Any]]:
        why = {
            "in_doubt": "it may have run before, and its result was lost. Check whether it took "
            "effect. Then supply its result, approve it to run it again, or reject it",
            "divergence": "it differs from the recorded run. Use a recorded result, approve it, "
            "supply a result, reject it, or go live",
            "approval": "it needs an approval. Approve or reject it",
        }[gate["kind"]]
        endpoint = self.owner.journal.endpoint
        # A warning goes to stderr also in a program that sets up no logging.
        logger.warning(
            "Continua: %s waits for your decision, and the program waits with it: %s. "
            "Decide in the console at %s/traces/%s, or with POST %s/v1/gates/%s/decision.",
            self._key,
            why,
            endpoint,
            self.owner.trace_id,
            endpoint,
            gate["id"],
        )
        body = {
            "client_call_id": self.client_call_id,
            "executor_id": self.owner.executor_id,
            "wait_ms": int(_CLAIM_WAIT * 1000),
        }
        while True:
            answer = yield from self.owner.journal.request(
                "POST", f"{self._path}:claim", body, hold=_CLAIM_WAIT
            )
            if answer is not None:
                logger.warning("Continua: %s has a decision: %s.", self._key, answer["action"])
                decided: dict[str, Any] = answer
                return decided

    def _recorded(self, answer: dict[str, Any]) -> Any:
        if answer.get("truncated"):
            self._error = ResultNotRecordedError(
                self._key,
                "the call ran, but its result was over 8 MiB, so the journal has only its start. "
                "The call does not run again.",
            )
            raise self._error
        if answer.get("diverged"):
            logger.warning(
                "Continua: %s got its recorded result, but it ran with other arguments than it "
                "has now. A step is the same step when it has the same name.",
                self._key,
            )
        if answer.get("args_edited"):
            logger.warning(
                "Continua: %s got its recorded result, but it ran with arguments that a person "
                "edited in Continua.",
                self._key,
            )
        if answer.get("reason"):
            logger.warning(
                "Continua: %s did not run. It got the recorded result of an earlier equal call.",
                self._key,
            )
        value: Any = answer.get("result")
        if answer.get("is_error") and self._kind == "tool":  # an MCP result has its error in it
            self._error = ToolError(
                self._key, value["type"], value["message"], replayed=True, hint=self._go_on(answer)
            )
            raise self._error
        return value

    def _go_on(self, answer: dict[str, Any]) -> str:
        """Say how to run a write again whose error is recorded."""
        return (
            "The same key gets this error again, and the tool does not run. To run it again, "
            f"fork the run before it: continua run --fork {self.owner.run_id} "
            f"--through {answer['seq'] - 1} -- COMMAND. Each later step runs again too."
        )

    def refuse_edit(self) -> None:
        """Say that the call did not run, because the tool cannot take the edited arguments."""
        self._abandon()

    def failed(self, error: Exception) -> Exception:
        """Return the error that the program gets for ``Failed``."""
        self._error = error
        return error

    def refused(self, text: str, error: Exception | None = None) -> None:
        """Record that the call ended without a result. The program gets the error as it is."""
        self._error = error
        self._refused = True
        self._completed(error=text)

    def lost_answer(self, text: str, error: Exception) -> None:
        """Record that nobody knows whether the call ran. The program gets the error as it is."""
        self._error = error
        self._unknown(text)

    def not_sent(self, error: Exception) -> None:
        """Record that the call did not run. The program gets the error as it is."""
        self._error = error
        self._abandon()

    def raised(self, error: Exception) -> None:
        """Record that the tool raised. For a write, a resume raises it again."""
        text = text_of(error)
        name = type(error).__name__
        self._error = ToolError(self._key, name, text)
        self._error.__cause__ = error
        self._completed(result={"type": name, "message": text}, is_error=True)

    def returned(self, value: Any, is_error: bool = False) -> None:
        """Record what the tool returned."""
        try:
            check_json(value, "the result")
            # The caller gets what a resume gets: a list for a tuple.
            self._value = json.loads(encode(value))
        except TypeError as error:
            text = f"The tool ran, but the journal cannot keep its result: {error}"
            self._unknown(text)
            self._error = ResultNotRecordedError(self._key, text)
            return
        self._completed(result=self._value, is_error=is_error)

    def settle(self) -> Flow[Any]:
        """Send the end of the call. Return the result of the tool, or raise its error."""
        assert self._end is not None
        if self.owner.forked:
            raise ContinuaError(
                f"{self._key} runs in the process that this one is a fork of. The result here is "
                "not recorded: end the forked process in the tool, with os._exit."
            )
        try:
            step = yield from self.owner.send_end(self._end)
        except ContinuaError as error:
            raise ResultNotRecordedError(
                self._key,
                f"the call ran, but the journal does not have its result: {error}",
                server_away=True,
            ) from (self._error or error)
        if (step.get("output") or {}).get("truncated"):
            logger.warning(
                "Continua: the result of %s is over 8 MiB. The journal keeps only its start, so "
                "a resume cannot return it.",
                self._key,
            )
        if self._error is not None:
            raise self._error
        return self._value

    def _completed(self, undelivered: bool = False, **end: Any) -> None:
        # Always with undelivered. Without it the server guesses, and takes the result of a call
        # that lost its attachment for one that the program did not get.
        body = {"client_call_id": self.client_call_id, "undelivered": undelivered, **end}
        self._end = (self._key, f"{self._path}:complete", body)

    def _abandon(self) -> None:
        body = {"client_call_id": self.client_call_id}
        self._end = (self._key, f"{self._path}:abandon", body)

    def _unknown(self, text: str) -> None:
        if self.effect == "read":
            self._abandon()  # a read runs again
        else:
            self._completed(undelivered=True, error=text, outcome_unknown=True)


def current_pass(tool: str, without: str | None = None) -> Pass | None:
    """Return the pass of the block around the call, or None outside of each block.

    ``without`` says how to call the tool without the journal.
    """
    if undoing.get():
        return None
    current = _current_pass.get()
    if current is not None:
        return current
    with _lock:
        active = bool(_active)
    without = without or f"To call the function without the journal, use {tool}.__wrapped__(...)."
    if active:
        raise ContinuaError(
            f"{tool!r} did not run: a run is active in this process, but not in this thread "
            "or task. A new thread does not get the run by itself: start it with "
            f"contextvars.copy_context().run(...) or asyncio.to_thread(...). {without}"
        )
    outer = os.environ.get(_ACTIVE_RUN)
    if outer:
        raise ContinuaError(
            f"{tool!r} did not run: the process that started this one was in the block of the run "
            f"{outer}, and a run does not reach another process. Call the tool in the process of "
            "the block, for example in a thread, or open a continua.run with a key of its own "
            f"here. {without}"
        )
    if multiprocessing.parent_process() is not None:
        _warn_worker(tool)
    return None


def _warn_worker(tool: str) -> None:
    """Warn once in a worker of multiprocessing: it can be older than the block of the run."""
    global _warned
    with _lock:
        warned, _warned = _warned, True
    if not warned:
        logger.warning(
            "Continua: %r runs without a journal in a worker process. If its parent is in a "
            "continua.run, a resume runs the call again: a run does not reach another process.",
            tool,
        )
