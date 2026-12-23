"""Requests to the journal of a Continua server, and the attachment of an executor to it.

The protocol is written once, for sync and async code, as flows. A flow is a generator that
yields a request to send or a number of seconds to sleep, and gets the response back.
``drive`` runs a flow with a blocking client, and ``adrive`` with an async one.
"""

from __future__ import annotations

import asyncio
import json
import logging
import socket
import threading
import time
from collections.abc import Generator
from dataclasses import dataclass
from functools import cached_property
from typing import Any, TypeVar

import httpx

from .exceptions import AuthenticationError, ContinuaError, JournalError, NetworkError

logger = logging.getLogger("continua")

T = TypeVar("T")

CONNECT_TIMEOUT = 2.0
# How long one request waits for its answer.
REQUEST_TIMEOUT = 30.0
# The server sends a newline on an attachment each 10 s. One that is silent for longer broke.
ATTACH_TIMEOUT = 45.0
_FIRST_RETRY_DELAY = 0.05
_MAX_RETRY_DELAY = 1.0

# The refusals that end: the server sees the attachment or its end, or the other process that
# owns the engine stops.
_RETRYABLE_CODES = {
    "executor_not_attached",
    "executor_attached",
    "engine_owned_elsewhere",
    "engine_schema_outdated",
}

# A 500 that ends: the server has a recorded value whose bytes changed, and cannot give it.
_PAYLOAD_DAMAGED = "payload_damaged"


@dataclass(frozen=True)
class Request:
    method: str
    path: str
    content: bytes | None
    timeout: float


Response = httpx.Response | httpx.TransportError | None
Flow = Generator[Request | float, Response, T]


class Journal:
    """The server that has the runs."""

    def __init__(self, endpoint: str, headers: httpx.Headers, timeout: float) -> None:
        self.endpoint = endpoint
        self.headers = headers
        # How long a request that gets no answer is sent again.
        self.timeout = timeout

    @cached_property
    def _client(self) -> httpx.Client:
        return httpx.Client(base_url=self.endpoint, headers=self.headers)

    @cached_property
    def _ssl_context(self) -> Any:
        # To make one takes long, and each async flow has a client of its own.
        return httpx.create_ssl_context()

    def close(self) -> None:
        if "_client" in self.__dict__:
            self._client.close()

    def drive(self, flow: Flow[T]) -> T:
        """Run the flow and block until it ends."""
        response: Response = None
        while True:
            try:
                step = flow.send(response)
            except StopIteration as stop:
                result: T = stop.value
                return result
            response = None
            if isinstance(step, float):
                time.sleep(step)
                continue
            try:
                response = self._client.request(
                    step.method, step.path, content=step.content, **_options(step)
                )
            except httpx.TransportError as error:
                response = error

    async def adrive(self, flow: Flow[T]) -> T:
        """Run the flow without blocking the event loop."""
        # A client belongs to one event loop, and a run can see more than one.
        async with httpx.AsyncClient(
            base_url=self.endpoint, headers=self.headers, verify=self._ssl_context
        ) as client:
            response: Response = None
            while True:
                try:
                    step = flow.send(response)
                except StopIteration as stop:
                    result: T = stop.value
                    return result
                response = None
                if isinstance(step, float):
                    await asyncio.sleep(step)
                    continue
                try:
                    response = await client.request(
                        step.method, step.path, content=step.content, **_options(step)
                    )
                except httpx.TransportError as error:
                    response = error

    def request(
        self,
        method: str,
        path: str,
        body: dict[str, Any] | None = None,
        *,
        timeout: float | None = None,
        hold: float = 0.0,
    ) -> Flow[Any]:
        """Send a request until it gets an answer, and return the JSON of the answer.

        Each request of the protocol can be sent again as it is: the server answers it as
        before. ``hold`` is how long the server can hold a request that has nothing wrong.

        Raises:
            JournalError: The server refused the request.
            NetworkError: There was no answer for ``timeout`` seconds.
        """
        content = None if body is None else encode(body).encode()
        timeout = self.timeout if timeout is None else timeout
        give_up = time.monotonic() + timeout
        delay = _FIRST_RETRY_DELAY
        retries = 0
        while True:
            wait = min(REQUEST_TIMEOUT, max(1.0, give_up - time.monotonic())) + hold
            sent = time.monotonic()
            response = yield Request(method, path, content, wait)
            error: ContinuaError
            if isinstance(response, httpx.Response):
                if response.is_success:
                    try:
                        return response.json() if response.content.strip() else None
                    except ValueError as cause:
                        error, retry = NetworkError(self._unreachable(cause), retries, cause), True
                else:
                    error, retry = self._refused(response)
            else:
                error, retry = NetworkError(self._unreachable(response), retries, response), True
            silent = isinstance(response, httpx.TimeoutException)
            if hold and not silent and time.monotonic() - sent > 1.0:
                # The server held the request and then broke it off, so it was there until now.
                # One that says nothing until the time is over can be gone for long.
                give_up, delay = time.monotonic() + timeout, _FIRST_RETRY_DELAY
            if not retry or time.monotonic() + delay > give_up:
                raise error
            if delay >= _MAX_RETRY_DELAY and retries < 6:
                logger.warning("Continua: %s. Trying again for up to %.0f s.", error, timeout)
            yield delay
            delay = min(2 * delay, _MAX_RETRY_DELAY)
            retries += 1

    @staticmethod
    def is_final(error: JournalError) -> bool:
        """Return whether the server refused the request itself, so it can never succeed."""
        return error.code == _PAYLOAD_DAMAGED or (
            (error.status_code or 0) < 500 and error.code not in _RETRYABLE_CODES
        )

    def _unreachable(self, cause: Exception | None) -> str:
        return f"Continua at {self.endpoint} does not answer: {str(cause) or type(cause).__name__}"

    def _refused(self, response: httpx.Response) -> tuple[ContinuaError, bool]:
        """Return the error of the response, and whether the same request can succeed later."""
        if response.status_code == 401:
            return AuthenticationError(), False
        try:
            body = response.json()
            code, message = str(body["code"]), str(body["message"])
        except (ValueError, KeyError, TypeError):
            code = "http_error"
            message = f"The server at {self.endpoint} answered {response.status_code}."
        retry = code in _RETRYABLE_CODES or (
            response.status_code >= 500
            and response.status_code != 501
            and code != _PAYLOAD_DAMAGED
        )
        return JournalError(message, code, response.status_code), retry


def _options(request: Request) -> dict[str, Any]:
    return {
        "headers": {"Content-Type": "application/json"} if request.content is not None else {},
        "timeout": httpx.Timeout(request.timeout, connect=CONNECT_TIMEOUT),
    }


def encode(value: Any) -> str:
    """Return the JSON of a value that ``check_json`` accepts."""
    return json.dumps(value, ensure_ascii=False, allow_nan=False, separators=(",", ":"))


def text_of(error: Exception) -> str:
    return str(error).encode("utf-8", "replace").decode()


def check_json(value: Any, where: str) -> None:
    """Raise TypeError when the value has no stable JSON form. ``where`` names it."""
    if value is None or isinstance(value, bool | int):
        return
    if isinstance(value, float):
        if value != value or value in (float("inf"), float("-inf")):
            raise TypeError(f"{where} is {value}, which JSON does not have")
    elif isinstance(value, str):
        try:
            value.encode()
        except UnicodeEncodeError:
            raise TypeError(f"{where} has a character that UTF-8 does not have") from None
    elif isinstance(value, list | tuple):
        for i, item in enumerate(value):
            check_json(item, f"{where}[{i}]")
    elif isinstance(value, dict):
        for key, item in value.items():
            if not isinstance(key, str):
                raise TypeError(f"{where} has the key {key!r}, which is not a string")
            check_json(key, f"a key of {where}")
            check_json(item, f"{where}[{key!r}]")
    else:
        raise TypeError(
            f"{where} is a {type(value).__name__}, which has no JSON form. Use strings, numbers, "
            "booleans, None, lists and dicts"
        )


class Attachment(threading.Thread):
    """Holds the attachment of an executor in a thread, and attaches again when it breaks.

    The server counts the executor as alive while the request is open. The thread is a daemon:
    when the process dies, so does the attachment.
    """

    def __init__(self, journal: Journal, executor: dict[str, Any]) -> None:
        super().__init__(name="continua-attachment", daemon=True)
        self.attached = threading.Event()
        self.executor = executor
        # True when a later pass has the run. This one does not get it back.
        self.taken = False
        self._journal = journal
        self._ended = threading.Event()
        self._lock = threading.Lock()
        self._socket: socket.socket | None = None

    def end(self) -> None:
        """End the attachment at once. It does not wait until the server sees it."""
        with self._lock:
            self._ended.set()
            if self._socket is not None:
                try:
                    # Unlike close, this wakes the thread that reads.
                    self._socket.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass  # the connection broke already

    def run(self) -> None:
        delay = _FIRST_RETRY_DELAY
        timeout = httpx.Timeout(ATTACH_TIMEOUT, connect=CONNECT_TIMEOUT)
        with httpx.Client(
            base_url=self._journal.endpoint, headers=self._journal.headers, timeout=timeout
        ) as client:
            while not self._ended.is_set():
                try:
                    self._hold(client)
                except Exception as error:  # a socket that end() shut down can raise anything
                    if not self._ended.is_set():
                        logger.debug("Continua: the attachment broke: %s", error)
                if self.attached.is_set():
                    delay = _FIRST_RETRY_DELAY
                self.attached.clear()
                self._ended.wait(delay)
                delay = min(2 * delay, _MAX_RETRY_DELAY)

    def _hold(self, client: httpx.Client) -> None:
        # Again before each attachment: the server can have lost the last registration.
        registered = client.post("/v1/executors", json=self.executor)
        if registered.status_code == 409 and registered.json().get("code") == "run_taken":
            self.taken = True
            self._ended.set()
        registered.raise_for_status()
        path = f"/v1/executors/{self.executor['executor_id']}/attach"
        with client.stream("GET", path) as response:
            response.raise_for_status()
            stream = response.extensions["network_stream"]
            with self._lock:
                if self._ended.is_set():
                    return
                self._socket = stream.get_extra_info("socket")
            self.attached.set()
            try:
                for _ in response.iter_raw():
                    pass
            finally:
                with self._lock:
                    self._socket = None
