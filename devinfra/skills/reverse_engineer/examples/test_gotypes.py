"""Garbling changes identifiers but preserves reflection tags and field offsets."""

import os
import re
import subprocess

import pytest_bazel
from python.runfiles import Runfiles


def test_gotypes(runfiles: Runfiles) -> None:
    gotypes = runfiles.root() / os.environ["GOTYPES"]
    binary = runfiles.root() / os.environ["V2_GARBLED"]
    result = subprocess.run([gotypes, binary], check=True, capture_output=True, text=True)
    assert "types base 0x" in result.stderr

    structs = re.findall(r"^type (\S+) struct \{\n(.*?)^\}", result.stdout, re.MULTILINE | re.DOTALL)
    [(name, fields)] = [(name, fields) for name, fields in structs if 'json:"host"' in fields]
    assert "ServerConfig" not in name
    assert not re.search(r"\b(Host|Port|Token)\b", fields)
    # ServerConfig contains a string (16 bytes), an int (8 bytes), then a string.
    for tag, offset in [("host", 0), ("port", 16), ("token,omitempty", 24)]:
        assert re.search(rf'json:"{tag}".*\+{offset:#x}\b', fields)

    filtered = subprocess.check_output([gotypes, "-filter", name, binary], text=True)
    assert fields in filtered
    assert 0 < len(re.findall("^type ", filtered, re.MULTILINE)) < len(structs)


if __name__ == "__main__":
    pytest_bazel.main()
