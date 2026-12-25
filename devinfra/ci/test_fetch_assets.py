import hashlib
import json
from pathlib import Path

import pytest
import pytest_bazel

from devinfra.buildbuddy import cli
from devinfra.buildbuddy.ci.bes import Invocation, Output
from devinfra.ci import release_assets

BIN = "bazel-out/k8-fastbuild/bin"


def output(label: str, path: str, uri: str, *, group: str = "default", aspect: str = "") -> Output:
    return Output(
        label=label, path=path, uri=uri, digest=hashlib.sha256(b"asset").hexdigest(), output_group=group, aspect=aspect
    )


@pytest.fixture
def registry(tmp_path: Path) -> Path:
    path = tmp_path / "artifact_targets.json"
    path.write_text(
        json.dumps(
            {
                "pins": {
                    "first": {"target": "//:first", "filename": "first.whl", "release": "gate"},
                    "second": {"target": "//:second", "filename": "second.zip", "release": "gate"},
                    "binary": {"target": "//:ignored", "filename": "ignored.whl", "release": "binary"},
                    "ungated": {"target": "//:ungated", "filename": "ungated.whl", "release": "ungated"},
                },
                "releases": {"gate": {"nixPackage": True}, "binary": {"nixPackage": False}, "ungated": {}},
            }
        )
    )
    return path


def test_nix_gate_builds_and_fetches_each_selected_pin(
    tmp_path: Path, registry: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    release_assets.main(["nix-wheel-inputs", "--artifact-targets", str(registry)])
    assert capsys.readouterr().out.splitlines() == [
        "bazel_targets=//:first //:second",
        "nix_checks=.#checks.x86_64-linux.artifact-gate .#checks.x86_64-linux.rugged-desktop-applications",
    ]
    monkeypatch.chdir(tmp_path)
    first_path = f"{BIN}/first.whl"
    second_path = f"{BIN}/second.zip"
    invocations = {
        "one": Invocation(
            outputs=[
                output("//:first", first_path, "bytestream://fake/first"),
                output("//:first", f"{BIN}/lint.txt", "bytestream://fake/lint", group="mypy"),
            ]
        ),
        "two": Invocation(
            outputs=[
                output("//:second", second_path, "bytestream://fake/second"),
                output("//:ignored", f"{BIN}/ignored.whl", "bytestream://fake/ignored"),
                output("//:first", f"{BIN}/aspect.whl", "bytestream://fake/aspect", aspect="lint%mypy"),
            ]
        ),
    }
    exports = []
    calls = []

    def fake_read(invocation_id: str) -> Invocation:
        exports.append(invocation_id)
        return invocations[invocation_id]

    def fake_run(*args: str, **_kwargs) -> bytes:
        calls.append(args)
        manifest_path = Path(args[-1])
        entries = json.loads(manifest_path.read_text())
        assert [(item["uri"], item["invocation_id"]) for item in entries] == [
            ("bytestream://fake/first", "one"),
            ("bytestream://fake/second", "two"),
        ]
        for entry in entries:
            destination = Path(entry["destination"])
            destination.parent.mkdir(parents=True, exist_ok=True)
            destination.write_bytes(b"asset")
        return b""

    monkeypatch.setattr(release_assets, "read", fake_read)
    monkeypatch.setattr(cli, "run", fake_run)

    release_assets.main(["fetch-nix-overrides", "--invocations", "one,two", "--artifact-targets", str(registry)])

    assert exports == ["one", "two"]
    assert len(calls) == 1
    assert calls[0][:3] == ("blob", "download", "--manifest")
    overrides = json.loads(capsys.readouterr().out)
    assert {key: Path(value).name for key, value in overrides.items()} == {"first": "first.whl", "second": "second.zip"}
    for value in overrides.values():
        assert Path(value).is_absolute()
        assert Path(value).read_bytes() == b"asset"


def test_rejects_registry_filename_that_differs_from_the_default_output(
    registry: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(
        release_assets,
        "read",
        lambda _invocation_id: Invocation(
            outputs=[output("//:first", f"{BIN}/renamed.whl", "bytestream://fake/renamed")]
        ),
    )

    with pytest.raises(SystemExit, match="filename"):
        release_assets.main(["fetch-nix-overrides", "--invocations", "one", "--artifact-targets", str(registry)])


@pytest.fixture
def invocation_with_gated_assets(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    monkeypatch.chdir(tmp_path)
    build = Invocation(
        outputs=[
            output("//:first", f"{BIN}/first.whl", "bytestream://fake/first"),
            output("//:second", f"{BIN}/second.zip", "bytestream://fake/second"),
        ]
    )
    monkeypatch.setattr(release_assets, "read", lambda _invocation_id: build)


@pytest.mark.usefixtures("invocation_with_gated_assets")
def test_surfaces_a_failed_bulk_download_without_emitting_overrides(
    registry: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    def fail_download(*_args: str, **_kwargs) -> bytes:
        raise cli.CLIError("HTTP 503: unavailable")

    monkeypatch.setattr(cli, "run", fail_download)

    with pytest.raises(SystemExit, match=r"failed to download 2 artifact.*HTTP 503"):
        release_assets.main(["fetch-nix-overrides", "--invocations", "one", "--artifact-targets", str(registry)])


@pytest.mark.usefixtures("invocation_with_gated_assets")
def test_rejects_a_download_that_does_not_materialize_the_resolved_asset(
    registry: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(cli, "run", lambda *_args, **_kwargs: b"")

    with pytest.raises(SystemExit, match=r"completed without creating .*/first.whl"):
        release_assets.main(["fetch-nix-overrides", "--invocations", "one", "--artifact-targets", str(registry)])


@pytest.mark.parametrize("failure", [None, "missing", "stale"])
def test_release_upload_uses_only_stamped_bytes_in_roster_order(
    tmp_path: Path,
    registry: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
    failure: str | None,
) -> None:
    monkeypatch.chdir(tmp_path)
    skills = tmp_path / "skills.json"
    skills.write_text('{"skills": []}')
    args = ["fetch-release", "--release", "gate", "--artifact-targets", str(registry), "--skills-registry", str(skills)]
    files = {"//:second": "second.zip", "//:first": "first.whl"}

    def read(identifier: str) -> Invocation:
        return Invocation(
            outputs=[
                Output(
                    label=label,
                    path=f"{BIN}/{name}",
                    output_group="default",
                    uri=f"bytestream://{identifier}/{name}",
                    digest=hashlib.sha256(f"{identifier}-{name}".encode()).hexdigest(),
                )
                for label, name in files.items()
            ]
        )

    def download(*args: str) -> bytes:
        for entry in json.loads(Path(args[-1]).read_text()):
            phase = entry["invocation_id"]
            path = Path(entry["destination"])
            if phase == "stamped" and path.name == "second.zip":
                if failure == "missing":
                    continue
                if failure == "stale":
                    phase = "unstamped"
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(f"{phase}-{path.name}")
        return b""

    monkeypatch.setattr(release_assets, "read", read)
    monkeypatch.setattr(cli, "run", download)
    release_assets.main([*args, "--invocations", "unstamped"])
    originals = [Path(line) for line in capsys.readouterr().out.splitlines()]
    assert [p.read_text() for p in originals] == ["unstamped-first.whl", "unstamped-second.zip"]

    if failure:
        reason = "without creating" if failure == "missing" else "does not match"
        with pytest.raises(SystemExit, match=reason):
            release_assets.main([*args, "--invocations", "stamped"])
        assert not capsys.readouterr().out
    else:
        release_assets.main([*args, "--invocations", "stamped"])
        upload = [Path(line) for line in capsys.readouterr().out.splitlines()]
        assert [p.read_text() for p in upload] == ["stamped-first.whl", "stamped-second.zip"]


if __name__ == "__main__":
    pytest_bazel.main()
