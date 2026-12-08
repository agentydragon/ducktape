import json
import os
import sys
from pathlib import Path

import pytest
import pytest_bazel
from python.runfiles import runfiles

from devinfra.js.debundle.lean.operations.materialize import main


@pytest.fixture
def authored_materialization(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> tuple[Path, Path, Path]:
    entry = tmp_path / "main.js"
    config = tmp_path / "config.yaml"
    modules = tmp_path / "modules"
    (modules / "main").mkdir(parents=True)
    config.write_text(
        """main_chunk_id: main
module_roots:
  main: main
inputs:
  root: .
  js_list_path: js-files.txt
unassigned_mode:
  main: { kind: inline_in_entry }
import_order:
  main: [answer]
"""
    )
    (modules / "main" / "answer.yaml").write_text(
        """members:
  - name: answer
    selector:
      binding: { name: answer, kind: variable_declarator }
"""
    )
    (tmp_path / "js-files.txt").write_text("main.js\n")
    out = tmp_path / "output"
    report = tmp_path / "verdict.json"
    context = runfiles.Create()
    assert context is not None
    operations = context.Rlocation(os.environ["OPERATIONS_CORE"])
    assert operations is not None
    monkeypatch.setattr(
        sys,
        "argv",
        [
            "materialize",
            "--operations",
            operations,
            "--entry",
            str(entry),
            "--config",
            str(config),
            "--modules-root",
            str(modules),
            "--out",
            str(out),
            "--report",
            str(report),
            "--chunk",
            "main",
            "main.js",
            "--renames",
            "off",
        ],
    )
    return entry, out, report


def test_materialize_certified_program(authored_materialization: tuple[Path, Path, Path]) -> None:
    entry, out, report = authored_materialization
    entry.write_text("const answer = 42; export { answer };")
    main()
    verdict = json.loads(report.read_bytes())
    assert verdict["status"] == "accepted"
    assert verdict["guarantee"] == "all-outcomes"
    assert verdict["reference"]["end"] == "normal"
    assert (out / "main.js").is_file()
    assert (out / "main" / "answer.mjs").is_file()


def test_materialize_uses_captured_deployment(authored_materialization: tuple[Path, Path, Path]) -> None:
    entry, out, report = authored_materialization
    entry.write_text("const answer = 42; Math.random(); export { answer };")
    deployment = entry.with_name("page.json")
    deployment.write_text(
        json.dumps(
            {
                "profile": "excalidraw-page",
                "origin": "https://example.test",
                "platform": "Linux",
                "userAgent": "test",
                "random": [{"bits": "3fe0000000000000", "radix36": "0.i"}],
            }
        )
    )
    sys.argv.extend(["--deployment", str(deployment)])
    for promise in ["ecmascript", "import-meta-absent-env", "window-startup"]:
        sys.argv.extend(["--host-promise", promise])
    main()
    verdict = json.loads(report.read_bytes())
    assert verdict["mode"] == "certified-startup"
    assert verdict["certificateStartup"]["candidateCertifiedNormal"] is True
    assert (out / "main.js").is_file()


def test_materialize_refuses_an_exact_split_with_incomplete_execution(
    authored_materialization: tuple[Path, Path, Path],
) -> None:
    entry, out, report = authored_materialization
    entry.write_text("const answer = 42; typeof unmodeledGlobal; export { answer };")
    with pytest.raises(RuntimeError, match="Operations exited 1") as exc:
        main()
    _, _, output = str(exc.value).partition("\n")
    verdict = json.loads(output)
    assert verdict["status"] == "rejected"
    assert verdict["guarantee"] == "all-outcomes"
    assert verdict["reference"]["end"] == "stopped"
    assert verdict["reference"]["ordinal"] == 1
    assert not out.exists()
    assert not report.exists()


if __name__ == "__main__":
    pytest_bazel.main()
