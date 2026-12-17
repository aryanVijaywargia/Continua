"""Hatch hook that puts the `continua` binary into a wheel (#465).

scripts/build_wheels.py sets CONTINUA_WHEEL_BINARY and CONTINUA_WHEEL_PLATFORM for each
release wheel. The binary goes to the wheel's `.data/scripts`, so an installer copies it to
the environment's `bin` (`Scripts` on Windows) and no Python process wraps it.

Without the variables (`uv build`, `uv sync`, `pip install` from source) the package is pure
Python and has no `continua` command. Do not give it one that only prints a message: with
`pip install --user` it would replace a real `continua` in the same directory.
"""

import os
from pathlib import Path
from typing import Any

from hatchling.builders.hooks.plugin.interface import BuildHookInterface


class BinaryHook(BuildHookInterface[Any]):
    def initialize(self, version: str, build_data: dict[str, Any]) -> None:
        binary = os.environ.get("CONTINUA_WHEEL_BINARY")
        if binary:
            build_data["shared_scripts"][binary] = Path(binary).name
            build_data["tag"] = f"py3-none-{os.environ['CONTINUA_WHEEL_PLATFORM']}"
            build_data["pure_python"] = False
