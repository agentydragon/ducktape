import json
import os
import sys
from dataclasses import dataclass
from pathlib import Path

import pytest
import pytest_bazel
from python.runfiles import runfiles

from devinfra.js.debundle.cli.materialize import main


@dataclass(frozen=True)
class Artifacts:
    entry: Path
    output: Path
    report: Path


@pytest.fixture
def authored_materialization(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Artifacts:
    entry = tmp_path / "main.js"
    config = tmp_path / "config.yaml"
    modules = tmp_path / "modules"
    (modules / "main").mkdir(parents=True)
    config.write_text(
        """main_chunk_id: main
inputs:
  root: .
  js_list_path: js-files.txt
chunks:
  main:
    module_roots: [main]
    unassigned_mode: { kind: inline_in_entry }
    import_order: [answer]
    imports: [{module: answer}]
"""
    )
    (modules / "main" / "answer.yaml").write_text(
        """imports: []
members:
  - name: answer
    selector:
      binding: { name: answer, kind: variable_declarator }
"""
    )
    (tmp_path / "js-files.txt").write_text("main.js\n")
    manifest = tmp_path / "modules.json"
    manifest.write_text(json.dumps([str(modules / "main" / "answer.yaml")]))
    out = tmp_path / "output"
    report = tmp_path / "verdict.json"
    context = runfiles.Create()
    assert context is not None
    debundle = context.Rlocation(os.environ["DEBUNDLE_CORE"])
    assert debundle is not None
    monkeypatch.setattr(
        sys,
        "argv",
        [
            "materialize",
            "--debundle",
            debundle,
            "--entry",
            str(entry),
            "--config",
            str(config),
            "--modules-root",
            str(modules),
            "--modules-manifest",
            str(manifest),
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
    return Artifacts(entry=entry, output=out, report=report)


def test_bazel_tree_placeholder(authored_materialization: Artifacts, monkeypatch: pytest.MonkeyPatch) -> None:
    entry = authored_materialization.entry
    out = authored_materialization.output
    report = authored_materialization.report
    entry.write_text("const answer = 42; export { answer };")
    monkeypatch.setattr(sys, "argv", [*sys.argv, "--bazel-tree-artifact"])
    out.mkdir()
    main()
    published = out / "main" / "answer.mjs"
    original = published.read_bytes()
    with pytest.raises(OSError, match="not empty"):
        main()
    assert published.read_bytes() == original
    assert not report.exists()


def test_materialize_certified_program(authored_materialization: Artifacts) -> None:
    entry = authored_materialization.entry
    out = authored_materialization.output
    report = authored_materialization.report
    entry.write_text("const answer = 42; export { answer };")
    # An adjacent file not in the action inputs must not affect the split.
    (entry.parent / "modules/main/undeclared.yaml").write_text("invalid: [")
    main()
    verdict = json.loads(report.read_bytes())
    assert verdict["status"] == "accepted"
    assert verdict["guarantee"] == "all_outcomes"
    assert verdict["reference"]["end"] == "normal"
    assert (out / "main.js").is_file()
    assert (out / "main" / "answer.mjs").is_file()


@pytest.mark.parametrize(
    ("selectors", "reason"),
    [
        (["modules/main/answer.yml"], "expected a .yaml selector"),
        (["modules-other/main/answer.yaml"], "outside modules root"),
        (["modules/main/answer.yaml", "modules/main2/answer.yaml"], "outside configured module_roots"),
        ([], "import_order names a missing selector module"),
    ],
)
def test_rejects_unconsumed_selectors(authored_materialization: Artifacts, selectors: list[str], reason: str) -> None:
    entry = authored_materialization.entry
    out = authored_materialization.output
    report = authored_materialization.report
    entry.write_text("const answer = 42; export { answer };")
    original = entry.parent / "modules/main/answer.yaml"
    contents = original.read_bytes()
    files = [entry.parent / selector for selector in selectors]
    for file in files:
        file.parent.mkdir(parents=True, exist_ok=True)
        if file != original:
            file.write_bytes(contents)
    entry.with_name("modules.json").write_text(json.dumps([str(file) for file in files]))
    with pytest.raises(RuntimeError, match="Debundle exited 1") as exc:
        main()
    verdict = json.loads(str(exc.value).partition("\n")[2])
    assert verdict["status"] == "rejected"
    assert reason in verdict["reason"]
    if files:
        assert str(files[-1]) in verdict["reason"]
    assert not out.exists()
    assert not report.exists()


def test_entry_imports_without_selectors(authored_materialization: Artifacts, monkeypatch: pytest.MonkeyPatch) -> None:
    entry = authored_materialization.entry
    out = authored_materialization.output
    report = authored_materialization.report
    entry.write_text('import { answer } from "./dep.js"; export { answer };')
    entry.with_name("dep.js").write_text("export const answer = 42;")
    config = entry.with_name("config.yaml")
    config.write_text(
        "main_chunk_id: main\ninputs: { root: ., js_list_path: js-files.txt }\n"
        "chunks: { main: { imports: [{chunk: dep}] } }\n"
    )
    entry.with_name("modules.json").write_text("[]")
    monkeypatch.setattr(sys, "argv", [*sys.argv, "--chunk", "dep", "dep.js"])
    main()
    assert json.loads(report.read_bytes())["certificateStartup"]["candidateCertifiedNormal"]
    assert set(out.iterdir()) == {out / "main.js", out / "dep.js"}
    assert "./dep.js" in (out / "main.js").read_text()


def test_entry_below_the_graph_root(authored_materialization: Artifacts, monkeypatch: pytest.MonkeyPatch) -> None:
    main_js = authored_materialization.entry
    out = authored_materialization.output
    report = authored_materialization.report
    root = main_js.parent
    (root / "workers").mkdir()
    entry = root / "workers" / "main.js"
    entry.write_text('import { offset } from "../offset.js"; const answer = 42; export { answer, offset };')
    (root / "offset.js").write_text("export const offset = 1;")
    config = root / "config.yaml"
    config.write_text(config.read_text().replace("[{module: answer}]", "[{chunk: offset}, {module: answer}]"))
    argv = [{str(main_js): str(entry), "main.js": "workers/main.js"}.get(arg, arg) for arg in sys.argv]
    monkeypatch.setattr(sys, "argv", [*argv, "--chunk", "offset", "offset.js"])
    main()
    assert json.loads(report.read_bytes())["entry"] == "workers/main.js"
    assert (out / "workers" / "main" / "answer.mjs").is_file()
    assert (out / "offset.js").is_file()


def test_failed_retry_invalidates_previous_verdict(authored_materialization: Artifacts) -> None:
    entry = authored_materialization.entry
    out = authored_materialization.output
    report = authored_materialization.report
    entry.write_text("const answer = 42; export { answer };")
    main()
    assert json.loads(report.read_bytes())["status"] == "accepted"
    published = (out / "main" / "answer.mjs").read_bytes()

    # The new program passes startup, but cannot replace the nonempty output directory.
    entry.write_text("const answer = 43; export { answer };")
    with pytest.raises(RuntimeError, match="Debundle exited 1") as exc:
        main()
    verdict = json.loads(str(exc.value).partition("\n")[2])
    assert verdict["status"] == "rejected"
    assert verdict["reference"]["end"] == "normal"
    assert "without replacing an existing path" in verdict["reason"]
    assert (out / "main" / "answer.mjs").read_bytes() == published
    assert not report.exists()


def test_materialize_reads_window_deployment(
    authored_materialization: Artifacts, monkeypatch: pytest.MonkeyPatch
) -> None:
    entry = authored_materialization.entry
    out = authored_materialization.output
    report = authored_materialization.report
    entry.write_text('const answer = 42; if (navigator.userAgent !== "Test Agent") throw 0; export { answer };')
    deployment = {"version": 1, "profile": "window", "navigator": {"userAgent": "Test Agent"}}
    config = entry.with_name("deployment.json")
    config.write_text(json.dumps(deployment))
    monkeypatch.setattr(sys, "argv", [*sys.argv, "--deployment", str(config)])
    main()
    verdict = json.loads(report.read_bytes())
    assert verdict["guarantee"] == "all_outcomes"
    assert verdict["deployment"] == deployment
    assert verdict["certificateStartup"]["world"] == "deployment"
    assert (out / "main" / "answer.mjs").is_file()


def test_materialize_checks_sort_observations_before_placement(
    authored_materialization: Artifacts, monkeypatch: pytest.MonkeyPatch
) -> None:
    entry = authored_materialization.entry
    out = authored_materialization.output
    report = authored_materialization.report
    entry.write_text(
        'const answer = 42; const rows = [{rank: "b"}, {rank: "a"}];'
        'rows.sort((a, b) => a.rank > b.rank ? 1 : -1); if (rows[0].rank !== "a") throw 1; export { answer };'
    )
    config = entry.with_name("deployment.json")
    monkeypatch.setattr(sys, "argv", [*sys.argv, "--deployment", str(config)])
    sort = {"property": "rank", "keys": [[98], [97]], "order": [1, 0]}
    deployment = {"version": 1, "profile": "window"}
    invalid = {**sort, "ordr": [0, 1]}
    config.write_text(json.dumps({**deployment, "startup": {"arraySorts": [invalid]}}))
    with pytest.raises(RuntimeError, match="Debundle exited 1") as exc:
        main()
    verdict = json.loads(str(exc.value).partition("\n")[2])
    assert verdict["status"] == "rejected"
    assert "startup.arraySorts[0].ordr" in verdict["reason"]
    assert "reference" not in verdict
    assert "moves" not in verdict
    assert not out.exists()
    assert not report.exists()

    valid = {**deployment, "startup": {"arraySorts": [sort]}}
    config.write_text(json.dumps(valid))
    main()
    receipt = json.loads(report.read_bytes())
    assert receipt["certificateStartup"]["arraySortsConsumed"] == 1
    assert receipt["deployment"] == valid
    assert (out / "main" / "answer.mjs").is_file()


def test_materialize_refuses_an_exact_split_with_incomplete_execution(authored_materialization: Artifacts) -> None:
    entry = authored_materialization.entry
    out = authored_materialization.output
    report = authored_materialization.report
    entry.write_text("const answer = 42; typeof unmodeledGlobal; export { answer };")
    with pytest.raises(RuntimeError, match="Debundle exited 1") as exc:
        main()
    _, _, output = str(exc.value).partition("\n")
    verdict = json.loads(output)
    assert verdict["status"] == "rejected"
    assert verdict["guarantee"] == "all_outcomes"
    assert verdict["reference"]["end"] == "stopped"
    assert verdict["reference"]["ordinal"] == 1
    assert not out.exists()
    assert not report.exists()


if __name__ == "__main__":
    pytest_bazel.main()
