import hashlib
import json
import sys

import pytest
import pytest_bazel

from devinfra.ci.reports import publish


def test_publish_updates_only_selected_namespace_and_removes_obsolete_artifacts(tmp_path, monkeypatch):
    history = tmp_path / "history"
    history.mkdir()
    (history / "README.md").write_text("Navigation stays at the root.\n")
    (history / "unrelated.txt").write_text("Keep this file.\n")
    names = ["report.md", "evidence.json", "manifest.json", "index.html", "attribution.json"]
    for kind in ["latency", "reliability"]:
        directory = history / kind
        directory.mkdir()
        for name in names:
            (directory / name).write_text(f"old {kind} snapshot\n")

    report = tmp_path / "report.html"
    report.write_bytes(
        b"<!doctype html>\r\n"
        b'<html lang="en"><head><meta charset="utf-8"><title>CI latency</title></head>\n'
        b'<body><main><h1>CI latency</h1><p>Read the <a href="https://example.test/run">run</a>.</p>\n'
        b'<table><caption>Queue time, seconds (n=3)</caption><thead><tr><th scope="col">Class</th>'
        b'<th scope="col">Median</th></tr></thead><tbody><tr><th scope="row">Python</th>'
        b"<td>12</td></tr></tbody></table></main></body></html>\n"
    )
    evidence = tmp_path / "evidence.json"
    evidence.write_text('{\n  "jobs": [1, 2, 3],\n  "label": "décembre"\n}\n')
    attribution = tmp_path / "attribution.json"
    attribution.write_text("[]\n")
    monkeypatch.setattr(publish, "git", lambda *_: "commit")
    sibling = history / "reliability"
    sibling_before = {path.name: path.read_bytes() for path in sibling.iterdir()}

    def publish_kind(kind, *extra_args):
        monkeypatch.setattr(
            sys,
            "argv",
            [
                "publish.py",
                "--source",
                "a" * 40,
                "--window-start",
                "2026-10-04T20:00:00+00:00",
                "--window-end",
                "2026-10-04T21:00:00+00:00",
                "--kind",
                kind,
                "--report",
                str(report),
                "--evidence",
                str(evidence),
                "--out",
                str(history),
                *extra_args,
            ],
        )
        publish.main()

    invalid = tmp_path / "invalid.json"
    invalid.write_text("[")
    with pytest.raises(json.JSONDecodeError):
        publish_kind("latency", "--attribution", str(invalid))
    assert (history / "latency" / "report.md").read_text() == "old latency snapshot\n"

    publish_kind("latency")

    latency = history / "latency"
    assert not (latency / "report.md").exists()
    published_evidence = (latency / "evidence.json").read_bytes()
    assert published_evidence == evidence.read_bytes()
    manifest = json.loads((latency / "manifest.json").read_text())
    assert manifest["source_devel_commit"] == "a" * 40
    assert manifest["window_start_utc"] == "2026-10-04T20:00:00+00:00"
    assert manifest["window_end_utc"] == "2026-10-04T21:00:00+00:00"
    assert manifest["attribution"] == "not collected"
    published_report = (latency / "index.html").read_bytes()
    assert published_report == report.read_bytes()
    assert manifest["evidence_sha256"] == hashlib.sha256(published_evidence).hexdigest()
    assert manifest["report_sha256"] == hashlib.sha256(published_report).hexdigest()
    assert not (latency / "attribution.json").exists()
    assert {path.name: path.read_bytes() for path in sibling.iterdir()} == sibling_before

    latency_after_publish = {path.name: path.read_bytes() for path in latency.iterdir()}
    publish_kind("reliability", "--attribution", str(attribution))

    reliability = history / "reliability"
    assert not (reliability / "report.md").exists()
    assert json.loads((reliability / "evidence.json").read_text()) == json.loads(evidence.read_text())
    assert json.loads((reliability / "manifest.json").read_text())["attribution"] == "measured"
    assert (reliability / "index.html").read_bytes() == report.read_bytes()
    assert (reliability / "attribution.json").read_bytes() == b"[]\n"
    attribution.write_text("[1, 2]\n")
    publish_kind("reliability", "--attribution", str(attribution))
    assert (reliability / "attribution.json").read_bytes() == attribution.read_bytes()
    assert {path.name: path.read_bytes() for path in latency.iterdir()} == latency_after_publish
    assert (history / "README.md").read_text() == "Navigation stays at the root.\n"
    assert (history / "unrelated.txt").read_text() == "Keep this file.\n"
    assert {path.name for path in history.iterdir()} == {"README.md", "unrelated.txt", "latency", "reliability"}


if __name__ == "__main__":
    pytest_bazel.main()
