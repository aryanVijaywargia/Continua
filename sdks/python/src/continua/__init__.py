"""Continua SDK for Python.

A simple SDK for tracing AI agent executions.

Example:
    from continua import Continua, trace, span, session

    # Initialize the client: http://localhost:8080, project "default"
    Continua.init()

    # Use session context to group traces
    with session("user_session_123"):
        @trace()
        def my_agent(query: str) -> str:
            with span("openai_call", kind="llm") as s:
                s.set_input({"query": query})
                result = call_openai(query)
                s.set_llm_response("gpt-4", query, result, tokens_in=100, tokens_out=50)
            return result

A run makes the calls of tools durable: a program that died goes on where it stopped.

    import continua

    @continua.tool
    def refund(order_id: str) -> str:
        return payments.refund(order_id)

    with continua.run("refund-agent", key="ticket-17"):
        refund("order-1")
"""

__version__ = "0.2.0"

from . import mcp
from ._connection import resolve_connection
from ._model import wrap
from ._run import RunContext, run
from ._tool import tool
from .batch import DeliveryStats, FlushResult
from .client import Continua
from .engine_control import EngineControlClient
from .exceptions import (
    AuthenticationError,
    CallDeniedError,
    ContinuaError,
    EngineRunContinuationDepthError,
    EngineRunNotFoundError,
    EngineRunNotTerminalError,
    EngineRunWaitTimeoutError,
    GateRejectedError,
    JournalError,
    NetworkError,
    RateLimitError,
    ResultNotRecordedError,
    RunBusyError,
    RunEndedError,
    StepNameError,
    ToolError,
    UndoWaitsError,
    ValidationError,
)
from .session import SessionContext, get_current_session, session
from .span import SpanContext, get_current_span, span
from .trace import TraceContext, get_current_trace, trace
from .worker import ActivityTaskContext, ActivityWorker, NonRetryableError

__all__ = [
    # Core client
    "Continua",
    "DeliveryStats",
    "FlushResult",
    "EngineControlClient",
    "resolve_connection",
    # Decorators and context managers
    "trace",
    "span",
    "session",
    "run",
    "tool",
    "wrap",
    "mcp",
    # Context classes
    "RunContext",
    "TraceContext",
    "SpanContext",
    "SessionContext",
    "ActivityTaskContext",
    "ActivityWorker",
    # Context getters
    "get_current_trace",
    "get_current_span",
    "get_current_session",
    # Exceptions
    "ContinuaError",
    "AuthenticationError",
    "EngineRunContinuationDepthError",
    "EngineRunNotFoundError",
    "EngineRunNotTerminalError",
    "EngineRunWaitTimeoutError",
    "NonRetryableError",
    "RateLimitError",
    "ValidationError",
    "NetworkError",
    "CallDeniedError",
    "GateRejectedError",
    "JournalError",
    "ResultNotRecordedError",
    "RunBusyError",
    "RunEndedError",
    "StepNameError",
    "ToolError",
    "UndoWaitsError",
]
