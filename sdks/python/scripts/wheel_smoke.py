#!/usr/bin/env python3
"""Install the packages that build_wheels.py made into clean environments and run them (#465).

- pip picks the wheel for this machine from <wheels dir>. `import continua` works, and the
  `continua` command is the binary: `continua --version` answers, and the server starts with
  an empty CONTINUA_HOME and reports the same version at GET /api/health.
- The pure-Python wheel and the sdist: `import continua` works, and the `continua` command
  fails and says where to get the binary.

It creates the environments in a temporary directory. pip gets the dependencies from PyPI.

Usage: python scripts/wheel_smoke.py <wheels dir>
"""

import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

PACKAGE = "continua-sdk"
IMPORT_CHECK = f"""
import continua
from importlib.metadata import version
assert continua.__version__ == version("{PACKAGE}"), continua.__version__
"""


def create_environment(path: Path, *pip_commands: list[str]) -> str:
    """Create a virtual environment, run pip, and return its `continua` command."""
    subprocess.run([sys.executable, "-m", "venv", str(path)], check=True)
    commands = path / ("Scripts" if os.name == "nt" else "bin")
    python = str(commands / "python")
    for arguments in pip_commands:
        pip = [python, "-m", "pip", "install", "--disable-pip-version-check", *arguments]
        subprocess.run(pip, check=True)
    subprocess.run([python, "-I", "-c", IMPORT_CHECK], check=True, cwd=path)
    command = shutil.which("continua", path=str(commands))
    assert command, f"no continua command in {commands}"
    return command


def check_server(command: str, version: str, home: Path) -> None:
    """Start the server in an empty `home` and check GET /api/health."""
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    server_settings = {"DATABASE_URL", "HOST", "CONTINUA_AUTH_TOKEN"}
    env = {key: value for key, value in os.environ.items() if key not in server_settings}
    env |= {"CONTINUA_HOME": str(home), "PORT": str(port)}
    server = subprocess.Popen([command], env=env)
    try:
        deadline = time.monotonic() + 60
        while True:
            assert server.poll() is None, f"the server exited with {server.returncode}"
            try:
                url = f"http://127.0.0.1:{port}/api/health"
                with urllib.request.urlopen(url, timeout=5) as response:
                    health = json.load(response)
                break
            except OSError:
                assert time.monotonic() < deadline, "no answer from GET /api/health in 60 s"
                time.sleep(0.5)
    finally:
        server.terminate()
        server.wait(timeout=30)
    assert health["status"] == "ok" and health["version"] == version, health
    assert (home / "continua.db").is_file()


def check_missing_binary(command: str) -> None:
    result = subprocess.run([command, "--version"], capture_output=True, text=True)
    assert result.returncode == 1, result
    assert "does not contain the continua binary" in result.stderr, result


def main() -> None:
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    wheels = Path(sys.argv[1]).resolve()
    pure_wheel = next(wheels.glob("*-py3-none-any.whl"))
    sdist = next(wheels.glob("*.tar.gz"))

    with tempfile.TemporaryDirectory() as temporary:
        work = Path(temporary)

        # --no-index: pip must take the wheel from this directory, also when PyPI has the same
        # version. The second command adds the dependencies.
        command = create_environment(
            work / "platform",
            ["--no-index", "--no-deps", "--find-links", str(wheels), PACKAGE],
            [PACKAGE],
        )
        # It prints "continua <version> (commit: ..., built: ...)".
        output = subprocess.run([command, "--version"], check=True, capture_output=True, text=True)
        print(f"wheel-smoke: {command}: {output.stdout.strip()}", flush=True)
        check_server(command, output.stdout.split()[1], work / "home")

        for package in (pure_wheel, sdist):
            check_missing_binary(create_environment(work / package.name, [str(package)]))

    print("wheel-smoke: the platform wheel, the pure-Python wheel and the sdist work")


if __name__ == "__main__":
    main()
