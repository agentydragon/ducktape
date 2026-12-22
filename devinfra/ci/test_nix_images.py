from __future__ import annotations

import json
import os
import subprocess
import sys
from collections.abc import Callable
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import pytest
import pytest_bazel
import yaml
from python.runfiles import Runfiles

from devinfra.ci import nix_images
from devinfra.ci.nix_images import BUILD_JOB, Image, changed_images, load_images
from devinfra.ci.testing.fake_crane import FakeCrane
from devinfra.oci.crane import CraneError
from devinfra.oci.oci import bazel_crane
from testing.git_repo import git, init_git_repo
from testing.threaded_http import serve_http_in_thread


def test_workflow_matches_roster_and_wait_build() -> None:
    workflow = yaml.load(
        (Runfiles.CreateOrRaise().root() / "ducktape/.github/workflows/nix-images.yml").read_text(),
        Loader=yaml.BaseLoader,
    )
    inputs = {p for image in load_images().values() for p in image.paths}
    for event in ("push", "pull_request", "pull_request_target"):
        assert set(workflow["on"][event]["paths"]) == inputs, event
    assert workflow["jobs"]["build"]["name"] == BUILD_JOB


def test_smoke_scripts_are_image_inputs() -> None:
    for image in load_images().values():
        if image.smoke is not None:
            assert image.smoke in image.paths or any(
                p.endswith("/**") and image.smoke.startswith(p.removesuffix("**")) for p in image.paths
            ), image.attr


@pytest.mark.parametrize(
    ("tool", "lookup"),
    [
        ("nix", lambda: nix_images.out_paths(["test-image"])),
        ("skopeo", lambda: nix_images._identity("docker-archive:local")),
    ],
)
def test_lookup_errors_reach_ci(
    tool: str,
    lookup: Callable[[], object],
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capfd: pytest.CaptureFixture[str],
) -> None:
    executable = tmp_path / tool
    executable.write_text(f"#!{sys.executable}\nimport sys\nsys.exit('{tool}: lookup failed')\n")
    executable.chmod(0o755)
    monkeypatch.setenv("PATH", str(tmp_path), prepend=os.pathsep)

    with pytest.raises(subprocess.CalledProcessError):
        lookup()

    assert capfd.readouterr().err == f"{tool}: lookup failed\n"


@pytest.mark.parametrize(
    ("status", "code", "absent"),
    [
        (404, "NAME_UNKNOWN", True),
        (404, "MANIFEST_UNKNOWN", True),
        (404, "UNKNOWN", False),
        (403, "DENIED", False),
        (500, "UNKNOWN", False),
    ],
)
def test_first_publish_requires_registry_evidence_of_absence(status: int, code: str, absent: bool) -> None:
    """Exercise crane's handling of an empty HEAD error and the registry's JSON GET error."""

    class Registry(BaseHTTPRequestHandler):
        def do_HEAD(self) -> None:
            self.send_response(status)
            self.end_headers()

        def do_GET(self) -> None:
            if self.path == "/v2/":
                self.send_response(200)
                self.end_headers()
                return
            if self.path != "/v2/guest/manifests/latest":
                self.send_error(400)
                return
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({"errors": [{"code": code, "message": "registry lookup"}]}).encode())

    with serve_http_in_thread(ThreadingHTTPServer(("127.0.0.1", 0), Registry)) as server:
        repo = f"127.0.0.1:{server.server_port}/guest"
        if absent:
            assert not nix_images.already_published(bazel_crane(), "unused", repo)
        else:
            with pytest.raises(CraneError, match=code):
                nix_images.already_published(bazel_crane(), "unused", repo)


@pytest.mark.parametrize(
    ("local", "remote", "skip"),
    [
        ((None, "config"), (None, "config"), True),
        ((None, "new"), (None, "old"), False),
        (("same-source", "new"), ("same-source", "old"), True),
        (("new-source", "new"), ("old-source", "old"), False),
    ],
)
def test_nix_identity_uses_the_resolved_manifest(
    local: tuple[str | None, str], remote: tuple[str | None, str], skip: bool, monkeypatch: pytest.MonkeyPatch
) -> None:
    crane = FakeCrane({"r/guest": {"latest": "sha256:manifest"}})
    identities = {"docker-archive:local": local, "docker://r/guest@sha256:manifest": remote}
    monkeypatch.setattr(nix_images, "_identity", identities.__getitem__)
    assert nix_images.already_published(crane, "docker-archive:local", "r/guest") is skip


def test_build_only_marks_images_that_pass_smoke(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.chdir(tmp_path)
    images = {attr: Image(attr=attr, repository=attr, paths=(), smoke=f"{attr}.sh") for attr in ("working", "broken")}
    for attr, status in [("working", 0), ("broken", 1)]:
        (tmp_path / f"{attr}.sh").write_text(f"exit {status}\n")
    outs = {attr: f"/nix/store/{attr}" for attr in images}
    monkeypatch.setattr(nix_images, "out_paths", lambda attrs: outs)
    monkeypatch.setattr(nix_images, "in_cache", lambda marker: False)
    # Model the Nix store at its CLI boundary. build and path-info succeed for both
    # images; the actual smoke scripts decide which marker reaches the store.
    nix = tmp_path / "nix"
    nix.write_text(
        f"#!{sys.executable}\n"
        """import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
if sys.argv[1] == "--eval":
    content = sys.argv[sys.argv.index("--argstr") + 2]
    if "--read-write-mode" in sys.argv:
        with Path("markers").open("a") as markers:
            markers.write(content)
    print("/nix/store/marker", end="")
"""
    )
    nix.chmod(0o755)
    (tmp_path / "nix-instantiate").symlink_to(nix)
    monkeypatch.setenv("PATH", str(tmp_path), prepend=os.pathsep)

    with pytest.raises(RuntimeError, match="broken: smoke test"):
        nix_images.build(images, list(images))

    assert (tmp_path / "markers").read_text() == "verified working /nix/store/working\n"


@pytest.fixture
def repo(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    monkeypatch.chdir(tmp_path)

    init_git_repo(tmp_path)
    git(tmp_path, "commit", "--quiet", "--allow-empty", "-m", "base")
    return tmp_path


@pytest.mark.parametrize(
    ("path", "expected"),
    [
        ("website/deep/page.html", ["website-image"]),
        ("flake.lock", sorted(load_images())),
        ("unrelated.txt", []),
        (
            "nix/nixos/modules/base.nix",
            [
                "agentplane-environment-firecracker-image",
                "agentplane-environment-vm-container-disk",
                "buildbuddy-kvm-worker-spike-container-disk",
                "cpap-gateway-container-disk",
            ],
        ),
    ],
)
def test_changed_images(repo: Path, path: str, expected: list[str]) -> None:
    (repo / path).parent.mkdir(parents=True, exist_ok=True)
    (repo / path).write_text("b")
    git(repo, "add", ".")
    git(repo, "commit", "--quiet", "-m", "change")
    assert changed_images(load_images(), "HEAD^1", "HEAD") == expected


def test_no_base_selects_every_image() -> None:
    images = load_images()
    assert changed_images(images, None, "HEAD") == sorted(images)


if __name__ == "__main__":
    pytest_bazel.main()
