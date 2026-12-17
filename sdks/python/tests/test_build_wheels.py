"""scripts/build_wheels.py accepts only a complete set of archives of the right version (#465)."""

import importlib.util
from pathlib import Path

import pytest

import continua

SCRIPT = Path(__file__).parent.parent / "scripts" / "build_wheels.py"
spec = importlib.util.spec_from_file_location("build_wheels", SCRIPT)
assert spec and spec.loader
build_wheels = importlib.util.module_from_spec(spec)
spec.loader.exec_module(build_wheels)

ENDINGS = [
    "darwin_amd64.tar.gz",
    "darwin_arm64.tar.gz",
    "linux_amd64.tar.gz",
    "linux_arm64.tar.gz",
    "windows_amd64.zip",
    "windows_arm64.zip",
]


def add_archives(dist: Path, version: str, endings: list[str] = ENDINGS) -> None:
    for ending in endings:
        (dist / f"continua_{version}_{ending}").touch()
    (dist / f"continua_{version}_checksums.txt").touch()


@pytest.mark.parametrize("version", [continua.__version__, "0.0.0-SNAPSHOT-13f63811"])
def test_accepts_the_package_version_and_a_snapshot(tmp_path: Path, version: str) -> None:
    add_archives(tmp_path, version)

    archives = build_wheels.find_archives(tmp_path)

    assert [path.name for path in archives.values()] == [
        f"continua_{version}_{ending}" for ending in ENDINGS
    ]


@pytest.mark.parametrize("missing", ENDINGS)
def test_refuses_a_missing_target(tmp_path: Path, missing: str) -> None:
    add_archives(tmp_path, continua.__version__, [e for e in ENDINGS if e != missing])

    with pytest.raises(SystemExit, match="expected one archive for each of"):
        build_wheels.find_archives(tmp_path)


def test_refuses_two_versions(tmp_path: Path) -> None:
    add_archives(tmp_path, continua.__version__, ENDINGS[:3])
    add_archives(tmp_path, "0.0.0-SNAPSHOT-13f63811", ENDINGS[3:])

    with pytest.raises(SystemExit, match="of one version"):
        build_wheels.find_archives(tmp_path)


@pytest.mark.parametrize("version", ["9.9.9", f"{continua.__version__}-rc.1"])
def test_refuses_a_release_that_is_not_the_package_version(tmp_path: Path, version: str) -> None:
    add_archives(tmp_path, version)

    with pytest.raises(SystemExit, match=f"continua {version}, but the package is"):
        build_wheels.find_archives(tmp_path)
