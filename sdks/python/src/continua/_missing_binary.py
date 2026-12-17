"""The `continua` command of a package built without the binary (see hatch_build.py)."""

import sys
from typing import NoReturn

MESSAGE = """\
continua: this installation of the Continua Python SDK does not contain the continua binary.
`import continua` works without it. Only the release wheels contain the binary. They exist for
macOS, Linux and Windows on amd64 and arm64.
To install the binary, see https://www.continua.in/docs/guides/installation
If another continua is installed, run it by its full path or outside this virtual environment."""


def main() -> NoReturn:
    sys.exit(MESSAGE)
