"""Go tools can resolve symbols in the repaired binary."""

import os
import re
import subprocess
from pathlib import Path

import pytest_bazel
from python.runfiles import Runfiles


def test_gosymtab(runfiles: Runfiles, tmp_path: Path) -> None:
    files = runfiles.root()
    binary = Path(str(files / os.environ["V2_GARBLED"]))
    repaired = tmp_path / "garbled.sym"
    # The rules_go runner locates the SDK from the workspace containing third_party/go.mod.
    workspace = Path(str(files / os.environ["GO_MOD"])).parent.parent
    goroot = subprocess.check_output([files / os.environ["GO"], "env", "GOROOT"], cwd=workspace, text=True).strip()
    go = str(Path(goroot) / "bin/go")
    env = dict(os.environ, GOROOT=goroot, GOCACHE=str(tmp_path / "gocache"))
    objdump = [go, "tool", "objdump", "-s", r"^main\.main$"]
    baseline = subprocess.run([*objdump, binary], env=env, capture_output=True, text=True, check=False)
    assert baseline.returncode != 0
    assert "no symbol section" in baseline.stderr

    subprocess.run([str(files / os.environ["GOSYMTAB"]), binary, repaired], check=True)
    symbols = subprocess.check_output([go, "tool", "nm", repaired], env=env, text=True)
    assert len(symbols.splitlines()) > 100
    assert re.search(r"^ *[0-9a-f]+ T runtime\.", symbols, re.MULTILINE)

    assembly = subprocess.check_output([*objdump, repaired], env=env, text=True)
    assert assembly.startswith("TEXT main.main")
    # A wrong text base can still disassemble but leaves call destinations unresolved.
    assert re.search(r"CALL .*\(SB\)", assembly)


if __name__ == "__main__":
    pytest_bazel.main()
