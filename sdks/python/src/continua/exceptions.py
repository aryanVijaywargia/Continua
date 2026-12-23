"""Custom exceptions for the Continua SDK."""

from __future__ import annotations


class ContinuaError(Exception):
    """Base exception for all Continua errors."""

    pass


class AuthenticationError(ContinuaError):
    """Raised when API authentication fails (401 Unauthorized).

    The server has CONTINUA_AUTH_TOKEN set, and the request sent no bearer token
    or a wrong one. Pass ``token=`` or set CONTINUA_AUTH_TOKEN.
    """

    def __init__(self, message: str = "Invalid or missing bearer token") -> None:
        super().__init__(message)
        self.message = message


class RateLimitError(ContinuaError):
    """Raised when the API rate limit is exceeded (429 Too Many Requests).

    Attributes:
        retry_after: Number of seconds to wait before retrying, if available
    """

    def __init__(
        self,
        message: str = "Rate limit exceeded",
        retry_after: int | None = None,
    ) -> None:
        super().__init__(message)
        self.message = message
        self.retry_after = retry_after


class ValidationError(ContinuaError):
    """Raised when the API rejects a request due to validation errors (400 Bad Request).

    Attributes:
        details: Additional validation error details from the API
    """

    def __init__(
        self,
        message: str = "Validation error",
        details: str | None = None,
    ) -> None:
        full_message = f"{message}: {details}" if details else message
        super().__init__(full_message)
        self.message = message
        self.details = details


class NetworkError(ContinuaError):
    """Raised when a network request fails after all retry attempts.

    Attributes:
        retry_count: Number of retry attempts made
        cause: The original exception that caused the failure
    """

    def __init__(
        self,
        message: str = "Network request failed",
        retry_count: int = 0,
        cause: Exception | None = None,
    ) -> None:
        full_message = f"{message} (after {retry_count} retries)"
        super().__init__(full_message)
        self.message = message
        self.retry_count = retry_count
        self.__cause__ = cause


class EngineRunNotTerminalError(ContinuaError):
    """Raised when an engine run has not yet reached a terminal state."""


class EngineRunNotFoundError(ContinuaError):
    """Raised when an engine run or related engine resource cannot be found."""


class EngineRunWaitTimeoutError(ContinuaError):
    """Raised when wait_for_terminal exceeds its timeout."""

    def __init__(self, run_id: str, timeout: float | None) -> None:
        if timeout is None:
            message = f"Timed out waiting for engine run {run_id}"
        else:
            message = f"Timed out waiting for engine run {run_id} after {timeout} seconds"
        super().__init__(message)
        self.run_id = run_id
        self.timeout = timeout


class EngineRunContinuationDepthError(ContinuaError):
    """Raised when continuation following exceeds the configured hop limit."""

    def __init__(self, run_id: str, max_continuations: int) -> None:
        message = (
            f"Exceeded continuation depth while waiting for engine run {run_id} "
            f"(max_continuations={max_continuations})"
        )
        super().__init__(message)
        self.run_id = run_id
        self.max_continuations = max_continuations


class JournalError(ContinuaError):
    """Raised when the Continua server refuses a request of ``continua.run``.

    A call that raises it did not run.

    Attributes:
        code: The error code of the server, such as "invalid_policy"
        status_code: The HTTP status
    """

    def __init__(self, message: str, code: str = "", status_code: int | None = None) -> None:
        super().__init__(message)
        self.code = code
        self.status_code = status_code


class RunEndedError(ContinuaError):
    """Raised when the run of ``continua.run`` has ended. A run that ended does not open again.

    Attributes:
        run_id: The run
        status: "completed", "failed" or "cancelled", or "ended" when it ended during the block
    """

    def __init__(self, message: str, run_id: str, status: str) -> None:
        super().__init__(message)
        self.run_id = run_id
        self.status = status


class RunBusyError(ContinuaError):
    """Raised when another pass works on the run, or when the run has another name or key.

    Attributes:
        run_id: The run
    """

    def __init__(self, message: str, run_id: str) -> None:
        super().__init__(message)
        self.run_id = run_id


class UndoWaitsError(ContinuaError):
    """Raised when an undo of the run began, and waits for you. The block did not run.

    Attributes:
        run_id: The run
    """

    def __init__(self, message: str, run_id: str) -> None:
        super().__init__(message)
        self.run_id = run_id


class StepNameError(ContinuaError):
    """Raised when a step name cannot tell steps apart. The call did not run.

    One pass uses the name for two different steps, or the name contains " > ", which marks a
    tool that another tool calls.
    """


class CallDeniedError(ContinuaError):
    """Raised when Continua does not let a call run.

    Attributes:
        step: The key of the step, such as "refund#1"
        reason: Why the call did not run
    """

    def __init__(self, step: str, reason: str) -> None:
        super().__init__(f"{step}: {reason}")
        self.step = step
        self.reason = reason


class GateRejectedError(CallDeniedError):
    """Raised when a user rejected the call at its gate.

    Attributes:
        gate_id: The gate
        comment: The comment of the decision, or None
    """

    def __init__(self, step: str, reason: str, gate_id: str, comment: str | None) -> None:
        super().__init__(step, reason)
        self.gate_id = gate_id
        self.comment = comment


class ToolError(ContinuaError):
    """Raised when a ``@continua.tool`` raised an exception under ``continua.run``.

    For a write, the first pass and each later pass get this same class, so your code takes the
    same way in both. A read runs again in a later pass. When the tool ran now, ``__cause__`` is
    the original exception.

    Attributes:
        step: The key of the step, such as "refund#1"
        type: The class name of the original exception, such as "CardDeclined"
        message: The text of the original exception
        replayed: True when the exception is the recorded one, and the tool did not run now
    """

    def __init__(
        self, step: str, type: str, message: str, replayed: bool = False, hint: str = ""
    ) -> None:
        recorded = " (recorded)" if replayed else ""
        super().__init__(f"{step}: {type}: {message}{recorded}" + (f". {hint}" if hint else ""))
        self.step = step
        self.type = type
        self.message = message
        self.replayed = replayed


class ResultNotRecordedError(ContinuaError):
    """Raised when the journal does not have the result of a call that ran.

    Attributes:
        step: The key of the step, such as "refund#1"
        server_away: True when the server did not answer after the call, so it can get the result
            later. False when the journal cannot keep the result
    """

    def __init__(self, step: str, reason: str, server_away: bool = False) -> None:
        super().__init__(f"{step}: {reason}")
        self.step = step
        self.server_away = server_away
