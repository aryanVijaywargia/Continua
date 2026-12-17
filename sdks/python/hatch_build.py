"""Hatch hooks that put the `continua` binary into a wheel (#465).

scripts/build_wheels.py sets CONTINUA_WHEEL_BINARY and CONTINUA_WHEEL_PLATFORM for each
release wheel. The binary goes to the wheel's `.data/scripts`, so an installer copies it to
the environment's `bin` (`Scripts` on Windows) and no Python process wraps it.

Without the variables (`uv build`, `uv sync`, `pip install` from source) the package is pure
Python, and its `continua` command says where to get the binary.
"""

import os
from pathlib import Path
from typing import Any

from hatchling.builders.hooks.plugin.interface import BuildHookInterface
from hatchling.metadata.plugin.interface import MetadataHookInterface

BINARY = os.environ.get("CONTINUA_WHEEL_BINARY")


class CommandHook(MetadataHookInterface):
    def update(self, metadata: dict[str, Any]) -> None:
        # An entry point would overwrite the binary: both install as `continua`.
        metadata["scripts"] = {} if BINARY else {"continua": "continua._missing_binary:main"}


class BinaryHook(BuildHookInterface[Any]):
    def initialize(self, version: str, build_data: dict[str, Any]) -> None:
        if BINARY:
            build_data["shared_scripts"][BINARY] = Path(BINARY).name
            build_data["tag"] = f"py3-none-{os.environ['CONTINUA_WHEEL_PLATFORM']}"
            build_data["pure_python"] = False
