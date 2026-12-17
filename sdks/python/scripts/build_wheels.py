#!/usr/bin/env python3
"""Build the release packages of the Python SDK from GoReleaser archives (#465).

It puts the binary of each `continua_<version>_<os>_<arch>` archive in <dist dir> into a wheel
for that platform, and compiles nothing. It also builds the pure-Python wheel and the sdist,
for every other platform. It needs `uv`, and publishes nothing.

It stops when an archive is missing, and when the archives of a release do not have the version
of this package. The archives of a snapshot can have any version.

Usage: python3 scripts/build_wheels.py <dist dir> <output dir>
Example, from the repository root:
    make release-snapshot && python3 sdks/python/scripts/build_wheels.py dist dist/wheels
"""

import os
import re
import struct
import subprocess
import sys
import tarfile
import tempfile
import zipfile
from pathlib import Path

SDK = Path(__file__).resolve().parent.parent
ARCHIVE = re.compile(r"continua_(.+)_(darwin|linux|windows)_(amd64|arm64)\.(?:tar\.gz|zip)")
TARGETS = [(goos, cpu) for goos in ("darwin", "linux", "windows") for cpu in ("amd64", "arm64")]


def uv_version(*arguments: str) -> str:
    command = ["uv", "version", "--short", "--project", str(SDK), *arguments]
    return subprocess.run(command, check=True, stdout=subprocess.PIPE, text=True).stdout.strip()


def find_archives(dist: Path) -> dict[tuple[str, str], Path]:
    """Return the archive of each target in `dist`, or exit."""
    names = [(path, ARCHIVE.fullmatch(path.name)) for path in sorted(dist.iterdir())]
    archives = [(match[2], match[3], match[1], path) for path, match in names if match]
    versions = {version for _, _, version, _ in archives}
    if sorted((goos, cpu) for goos, cpu, _, _ in archives) != TARGETS or len(versions) != 1:
        expected = ", ".join(f"{goos}_{cpu}" for goos, cpu in TARGETS)
        found = ", ".join(path.name for *_, path in archives) or "none"
        sys.exit(
            f"build_wheels: expected one archive for each of {expected}, all of one version, "
            f"in {dist}. Found: {found}"
        )
    version = versions.pop()
    # uv writes a version such as 0.2.0-rc.1 as 0.2.0rc1. --dry-run changes no file.
    package = uv_version()
    if "-SNAPSHOT-" not in version and uv_version("--frozen", "--dry-run", version) != package:
        sys.exit(f"build_wheels: the archives are continua {version}, but the package is {package}")
    return {(goos, cpu): path for goos, cpu, _, path in archives}


def macos_minimum(binary: bytes) -> str:
    """Return the oldest macOS that the Go linker wrote into a Mach-O binary, such as 12_0."""
    commands = struct.unpack_from("<I", binary, 16)[0]
    offset = 32
    for _ in range(commands):
        command, size = struct.unpack_from("<II", binary, offset)
        if command == 0x32:  # LC_BUILD_VERSION
            minimum = struct.unpack_from("<I", binary, offset + 12)[0]
            return f"{minimum >> 16}_{minimum >> 8 & 0xFF}"
        offset += size
    raise ValueError("the macOS binary has no LC_BUILD_VERSION load command")


def platform_tag(goos: str, goarch: str, binary: bytes) -> str:
    if goos == "windows":
        return f"win_{goarch}"
    if goos == "darwin":
        return f"macosx_{macos_minimum(binary)}_{'arm64' if goarch == 'arm64' else 'x86_64'}"
    # The Linux binary is static (CGO_ENABLED=0), so it needs no libc, glibc or musl. It does
    # need Linux 3.2 (Go 1.24+), which rules out the manylinux tags before 2_17 (CentOS 7).
    cpu = "aarch64" if goarch == "arm64" else "x86_64"
    return f"manylinux_2_17_{cpu}.musllinux_1_1_{cpu}"


def read_binary(archive: Path) -> bytes:
    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive) as files:
            return files.read("continua.exe")
    with tarfile.open(archive) as files:
        member = files.extractfile("continua")
        assert member is not None
        return member.read()


def build(out: Path, kind: str, **env: str) -> None:
    command = ["uv", "build", kind, "--out-dir", str(out), str(SDK)]
    subprocess.run(command, check=True, env=os.environ | env)


def main() -> None:
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    dist, out = Path(sys.argv[1]), Path(sys.argv[2]).resolve()
    archives = find_archives(dist)

    build(out, "--sdist")
    build(out, "--wheel")
    for (goos, goarch), archive in archives.items():
        contents = read_binary(archive)
        with tempfile.TemporaryDirectory() as work:
            binary = Path(work) / ("continua.exe" if goos == "windows" else "continua")
            binary.write_bytes(contents)
            binary.chmod(0o755)
            build(
                out,
                "--wheel",
                CONTINUA_WHEEL_BINARY=str(binary),
                CONTINUA_WHEEL_PLATFORM=platform_tag(goos, goarch, contents),
            )


if __name__ == "__main__":
    main()
