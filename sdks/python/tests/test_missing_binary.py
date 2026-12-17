"""The `continua` command of an installation without the binary (#465)."""

import subprocess
import sys
from pathlib import Path


def test_continua_command_without_the_binary_says_where_to_get_it() -> None:
    # `uv run pytest` installs the package from source, which has no binary.
    command = Path(sys.executable).parent / "continua"

    result = subprocess.run([command, "--version"], capture_output=True, text=True)

    assert result.returncode == 1
    assert result.stdout == ""
    assert "does not contain the continua binary" in result.stderr
    assert "https://www.continua.in/docs/guides/installation" in result.stderr
