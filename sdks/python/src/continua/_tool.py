"""``@continua.tool``: a function whose calls are steps of the run around them."""

from __future__ import annotations

import functools
import inspect
import json
import string
from collections.abc import Callable
from typing import Any, TypeVar, overload

from ._journal import encode
from ._run import Call, Effect, Execute, Pass, Recorded, check_json, current_pass
from .exceptions import ContinuaError

F = TypeVar("F", bound=Callable[..., Any])


@overload
def tool(function: F, /) -> F: ...


@overload
def tool(
    *,
    effect: Effect = "write",
    name: str | None = None,
    step: str | None = None,
    undo: Any = None,
    approval: Any = None,
) -> Callable[[F], F]: ...


def tool(
    function: F | None = None,
    /,
    *,
    effect: Effect = "write",
    name: str | None = None,
    step: str | None = None,
    undo: Any = None,
    approval: Any = None,
) -> F | Callable[[F], F]:
    """Record the calls of a function as steps of the ``continua.run`` around them.

    A call that the journal has a result for returns that result, and the function does not
    run. Outside of a run, the function runs as it is.

        @continua.tool(effect="read")
        def find_order(ticket: str) -> dict: ...

        @continua.tool(step="refund-{order_id}")
        async def refund(order_id: str, amount: int) -> str: ...

    The arguments and the result must be JSON values. The caller gets the result as JSON gives
    it back, so a tuple becomes a list. When the function raises, the caller gets ToolError.

    Args:
        effect: "write" when the function changes something, or "read". A read that broke off
            runs again. A write that broke off never does without a decision of the user.
            A read cannot call a write
        name: The name of the tool. Defaults to the name of the function
        step: The step name, which can use arguments: "refund-{order_id}". Defaults to the
            tool name. Two calls that run at the same time need two step names
        undo: Not built yet
        approval: Not built yet
    """
    if undo is not None or approval is not None:
        raise NotImplementedError(
            "@continua.tool does not take undo= and approval= yet. Story 5.4 builds them: "
            "https://github.com/aryanVijaywargia/Continua/issues/609"
        )
    if effect not in ("read", "write"):
        raise ValueError(f'effect is "read" or "write", not {effect!r}')

    def decorate(function: F) -> F:
        return _wrap(function, effect, name or function.__name__, step)

    return decorate if function is None else decorate(function)


def _wrap(function: F, effect: Effect, name: str, step: str | None) -> F:
    if inspect.isgeneratorfunction(function) or inspect.isasyncgenfunction(function):
        raise TypeError(f"{name!r} is a generator. @continua.tool needs a function that returns")
    signature = inspect.signature(function)
    # The object of a method is not an argument of the step.
    method = next(iter(signature.parameters), "") in ("self", "cls")
    if step is not None:
        _check_step_name(step, list(signature.parameters)[method:])

    def start(
        run: Pass, args: tuple[Any, ...], kwargs: dict[str, Any]
    ) -> tuple[Call, inspect.BoundArguments]:
        bound = signature.bind(*args, **kwargs)
        bound.apply_defaults()
        arguments = dict(bound.arguments)
        owner = arguments.pop(next(iter(arguments))) if method else None
        for key, value in arguments.items():
            check_json(value, f"the argument {key!r} of {name!r}")
        arguments = json.loads(encode(arguments))
        step_name = name if step is None else step.format_map(arguments)
        return run.start(function, owner, name, step_name, effect, arguments), bound

    def edit(call: Call, bound: inspect.BoundArguments, edited: dict[str, Any] | None) -> None:
        if edited is None:
            return
        names = list(bound.arguments)[method:]
        if not isinstance(edited, dict) or set(edited) != set(names):
            call.refuse_edit()
            raise ContinuaError(
                f"{name!r} did not run: its approval has other arguments than {names}"
            )
        bound.arguments.update(edited)

    if inspect.iscoroutinefunction(function):

        @functools.wraps(function)
        async def async_tool(*args: Any, **kwargs: Any) -> Any:
            run = current_pass(name)
            if run is None:
                return await function(*args, **kwargs)
            call, bound = start(run, args, kwargs)
            with call:
                answer = await run.journal.adrive(call.begin())
                if isinstance(answer, Recorded):
                    return answer.value
                assert isinstance(answer, Execute)
                edit(call, bound, answer.edited)
                call.started = True
                try:
                    call.returned(await function(*bound.args, **bound.kwargs))
                except Exception as error:
                    call.raised(error)
                return await run.journal.adrive(call.settle())

        return async_tool  # type: ignore[return-value]

    @functools.wraps(function)
    def sync_tool(*args: Any, **kwargs: Any) -> Any:
        run = current_pass(name)
        if run is None:
            return function(*args, **kwargs)
        call, bound = start(run, args, kwargs)
        with call:
            answer = run.journal.drive(call.begin())
            if isinstance(answer, Recorded):
                return answer.value
            assert isinstance(answer, Execute)
            edit(call, bound, answer.edited)
            call.started = True
            try:
                call.returned(function(*bound.args, **bound.kwargs))
            except Exception as error:
                call.raised(error)
            return run.journal.drive(call.settle())

    return sync_tool  # type: ignore[return-value]


def _check_step_name(step: str, parameters: list[str]) -> None:
    if not step:
        raise ValueError("step cannot be empty")
    for _, field, _, _ in string.Formatter().parse(step):
        if field is not None and field.split(".")[0].split("[")[0] not in parameters:
            raise ValueError(f"step uses {{{field}}}, which is not an argument of the function")
