"""Audit the temporary patches: each one must still be needed.

Takes one temporary patch at a time out of the installed LiteLLM and runs that
patch's test, test_<patch>.py, against the proxy without it. The test must
fail. When it passes, upstream has fixed the bug and the patch is to be deleted,
or the test does not cover what the patch fixes.
"""

import os
import subprocess
import sys
import sysconfig
from pathlib import Path

import pytest

HERE = Path(__file__).resolve().parent
PATCHES = HERE.parents[1] / "patches" / "temporary"


def patch_installed(patch: Path, direction: str) -> None:
    options = ["--batch", "--fuzz=0", "--quiet", "--no-backup-if-mismatch", "--strip=1"]
    installed = sysconfig.get_path("purelib")
    subprocess.run(["patch", direction, *options, "--directory", installed, "--input", str(patch)], check=True)


def main() -> int:
    unproven = []
    for patch in sorted(PATCHES.glob("*.patch")):
        test = HERE / f"test_{patch.stem.replace('-', '_')}.py"
        if not test.exists():
            unproven.append(f"{patch.name}: it has no {test.name}")
            continue
        patch_installed(patch, "--reverse")
        try:
            # A wide terminal keeps each failure's reason on its summary line.
            command = [sys.executable, "-m", "pytest", "--quiet", "--exitfirst", "--tb=line", str(test)]
            run = subprocess.run(
                command, check=False, capture_output=True, text=True, env={**os.environ, "COLUMNS": "400"}
            )
        finally:
            patch_installed(patch, "--forward")
        if run.returncode == pytest.ExitCode.OK:
            unproven.append(
                f"{patch.name}: {test.name} passes without it. Upstream fixed the bug, so delete the patch; "
                "if the bug is still there, the test does not cover it."
            )
        elif run.returncode == pytest.ExitCode.TESTS_FAILED:
            failures = [line for line in run.stdout.splitlines() if line.startswith(("FAILED", "ERROR"))]
            print(f"{patch.name} is needed:", *failures, sep="\n  ", flush=True)
        else:
            unproven.append(f"{patch.name}: {test.name} did not run without it:\n{run.stdout}{run.stderr}")
    if unproven:
        print(*unproven, sep="\n", file=sys.stderr)
    return 1 if unproven else 0


if __name__ == "__main__":
    sys.exit(main())
