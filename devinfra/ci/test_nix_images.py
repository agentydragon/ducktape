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
            assert nix_images.matching_published_manifest(bazel_crane(), "unused", repo) is None
        else:
            with pytest.raises(CraneError, match=code):
                nix_images.matching_published_manifest(bazel_crane(), "unused", repo)


@pytest.mark.parametrize(
    ("local", "remote", "manifest"),
    [
        ((None, "config"), (None, "config"), "sha256:manifest"),
        ((None, "new"), (None, "old"), None),
        (("same-source", "new"), ("same-source", "old"), "sha256:manifest"),
        (("new-source", "new"), ("old-source", "old"), None),
    ],
)
def test_nix_identity_uses_the_resolved_manifest(
    local: tuple[str | None, str], remote: tuple[str | None, str], manifest: str | None, monkeypatch: pytest.MonkeyPatch
) -> None:
    crane = FakeCrane({"r/guest": {"latest": "sha256:manifest"}})
    identities = {"docker-archive:local": local, "docker://r/guest@sha256:manifest": remote}
    monkeypatch.setattr(nix_images, "_identity", identities.__getitem__)
    assert nix_images.matching_published_manifest(crane, "docker-archive:local", "r/guest") == manifest


@pytest.mark.parametrize(
    ("labels", "expected"),
    [
        (
            {
                nix_images.OUTPUT_PATH_LABEL: "/nix/store/output-image",
                nix_images.OUTPUT_MANIFEST_LABEL: "sha256:latest",
            },
            True,
        ),
        (
            {nix_images.OUTPUT_PATH_LABEL: "/nix/store/other-image", nix_images.OUTPUT_MANIFEST_LABEL: "sha256:latest"},
            False,
        ),
        (
            {
                nix_images.OUTPUT_PATH_LABEL: "/nix/store/output-image",
                nix_images.OUTPUT_MANIFEST_LABEL: "sha256:stale-latest",
            },
            False,
        ),
    ],
)
def test_output_fast_path_requires_current_manifest_binding(
    labels: dict[str, str], expected: bool, monkeypatch: pytest.MonkeyPatch
) -> None:
    crane = FakeCrane({"r/guest": {"latest": "sha256:latest", nix_images.OUTPUT_METADATA_TAG: "sha256:metadata"}})
    monkeypatch.setattr(nix_images, "_json_output", lambda *args: {"config": {"Labels": labels}})
    assert nix_images.output_is_latest(crane, "r/guest", "/nix/store/output-image") is expected


def test_output_fast_path_misses_when_metadata_tag_is_absent() -> None:
    crane = FakeCrane({"r/guest": {"latest": "sha256:latest"}})
    assert not nix_images.output_is_latest(crane, "r/guest", "/nix/store/output-image")


def test_output_fast_path_misses_when_metadata_labels_are_malformed(monkeypatch: pytest.MonkeyPatch) -> None:
    crane = FakeCrane({"r/guest": {"latest": "sha256:latest", nix_images.OUTPUT_METADATA_TAG: "sha256:metadata"}})
    monkeypatch.setattr(nix_images, "_json_output", lambda *args: {"config": {"Labels": None}})
    assert not nix_images.output_is_latest(crane, "r/guest", "/nix/store/output-image")


def test_output_fast_path_rechecks_latest_after_metadata_lookup(monkeypatch: pytest.MonkeyPatch) -> None:
    crane = FakeCrane({"r/guest": {nix_images.OUTPUT_METADATA_TAG: "sha256:metadata"}})
    digests = iter(["sha256:before", "sha256:after"])
    monkeypatch.setattr(nix_images, "registry_digest", lambda _crane, _repo: next(digests))
    monkeypatch.setattr(
        nix_images,
        "_json_output",
        lambda *args: {
            "config": {
                "Labels": {
                    nix_images.OUTPUT_PATH_LABEL: "/nix/store/output-image",
                    nix_images.OUTPUT_MANIFEST_LABEL: "sha256:before",
                }
            }
        },
    )
    assert not nix_images.output_is_latest(crane, "r/guest", "/nix/store/output-image")


def test_publish_skips_archive_build_for_verified_current_output(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    summary = tmp_path / "summary.md"
    monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(summary))
    monkeypatch.setattr(nix_images, "out_paths", lambda attrs: {"test-image": "/nix/store/output-image"})
    monkeypatch.setattr(nix_images, "marker_path", lambda attr, out: f"verified {attr} {out}")
    monkeypatch.setattr(nix_images, "in_cache", lambda marker: True)
    monkeypatch.setattr(nix_images, "Crane", object)
    monkeypatch.setattr(nix_images, "output_is_latest", lambda crane, repository, out: True)
    monkeypatch.setattr(nix_images.subprocess, "run", lambda *args, **kwargs: pytest.fail("unexpected build or push"))

    nix_images.publish(Image("test-image", "r/guest", (), None), "0123456789abcdef")

    assert "not building or pushing" in summary.read_text()


def test_output_metadata_mutates_the_exact_manifest_under_one_tag(monkeypatch: pytest.MonkeyPatch) -> None:
    calls: list[tuple[list[str], bool]] = []
    monkeypatch.setattr(nix_images.subprocess, "run", lambda args, *, check: calls.append((args, check)))

    nix_images.record_output_metadata("r/guest", "/nix/store/output-image", "sha256:manifest")

    assert calls == [
        (
            [
                "crane",
                "mutate",
                "--label",
                f"{nix_images.OUTPUT_PATH_LABEL}=/nix/store/output-image",
                "--label",
                f"{nix_images.OUTPUT_MANIFEST_LABEL}=sha256:manifest",
                "--tag",
                "r/guest:nix-output",
                "r/guest@sha256:manifest",
            ],
            True,
        )
    ]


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
        nix_images.build(images, list(images), tmp_path / "upload-roots.json")

    assert (tmp_path / "markers").read_text() == "verified working /nix/store/working\n"
    roots = json.loads((tmp_path / "upload-roots.json").read_text())
    assert roots == {"archives": outs, "reusable": [], "markers": {"working": "/nix/store/marker"}}


def test_stale_marker_does_not_skip_an_uncached_archive(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.chdir(tmp_path)
    archive = "/nix/store/image-archive"
    images = {"image": Image(attr="image", repository="image", paths=(), smoke=None, nixos_guest="guest")}
    monkeypatch.setattr(nix_images, "out_paths", lambda _: {"image": archive})
    monkeypatch.setattr(nix_images, "marker_path", lambda *_args, **_kwargs: "/nix/store/image-marker")
    monkeypatch.setattr(nix_images, "in_cache", lambda path: path.endswith("image-marker"))
    monkeypatch.setattr(nix_images, "_store_has", lambda _: True)
    monkeypatch.setattr(
        nix_images,
        "guest_cache_paths",
        lambda *_args: {"image": ["/nix/store/guest", "/nix/store/kernel", "/nix/store/kernel-dev"]},
    )
    commands: list[list[str]] = []

    nix = tmp_path / "nix"
    nix.write_text(
        f"#!{sys.executable}\n"
        "import json, sys\n"
        "from pathlib import Path\n"
        "Path('nix-args').write_text(json.dumps(sys.argv[1:]))\n"
        "Path('roots-at-build').write_text(Path('upload-roots.json').read_text())\n"
    )
    nix.chmod(0o755)
    monkeypatch.setenv("PATH", str(tmp_path), prepend=os.pathsep)

    nix_images.build(images, ["image"], tmp_path / "upload-roots.json")
    commands.append(json.loads((tmp_path / "nix-args").read_text()))

    assert commands == [["build", "--keep-going", "--no-link", ".#image"]]
    assert json.loads((tmp_path / "roots-at-build").read_text()) == {
        "archives": {"image": archive},
        "reusable": ["/nix/store/guest", "/nix/store/kernel", "/nix/store/kernel-dev"],
        "markers": {},
    }
    roots = json.loads((tmp_path / "upload-roots.json").read_text())
    assert roots == {
        "archives": {"image": archive},
        "reusable": ["/nix/store/guest", "/nix/store/kernel", "/nix/store/kernel-dev"],
        "markers": {"image": "/nix/store/image-marker"},
    }


def test_guest_cache_paths_evaluate_multiple_guests_together(monkeypatch: pytest.MonkeyPatch) -> None:
    images = {
        "vm": Image(
            attr="vm",
            repository="vm",
            paths=(),
            smoke=None,
            nixos_guest="agentplane-environment-vm",
            nixos_image="qemu-efi",
        ),
        "plain": Image(attr="plain", repository="plain", paths=(), smoke=None),
    }
    calls: list[tuple[str, ...]] = []

    def evaluate(*args: str) -> dict[str, dict[str, str]]:
        calls.append(args)
        return {
            "vm": {"system": "/nix/store/system", "kernel": "/nix/store/kernel", "kernel_dev": "/nix/store/kernel-dev"}
        }

    monkeypatch.setattr(nix_images, "_json_output", evaluate)

    assert nix_images.guest_cache_paths(images, ["vm", "plain"]) == {
        "vm": ["/nix/store/system", "/nix/store/kernel", "/nix/store/kernel-dev"]
    }
    assert len(calls) == 1
    assert calls[0][3] == ".#nixosConfigurations"
    assert 'system.build.images."qemu-efi".passthru.config' in calls[0][-1]


def test_verified_build_does_not_prepare_guest_roots(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    image = Image(attr="vm", repository="vm", paths=(), smoke=None, nixos_guest="guest")
    monkeypatch.setattr(nix_images, "out_paths", lambda _: {"vm": "/nix/store/archive"})
    monkeypatch.setattr(nix_images, "marker_path", lambda *_args, **_kwargs: "/nix/store/marker")
    monkeypatch.setattr(nix_images, "in_cache", lambda _: True)
    monkeypatch.setattr(
        nix_images, "guest_cache_paths", lambda *_args: pytest.fail("verified image evaluated guest roots")
    )

    nix_images.build({"vm": image}, ["vm"], tmp_path / "upload-roots.json")

    assert json.loads((tmp_path / "upload-roots.json").read_text()) == {"archives": {}, "reusable": [], "markers": {}}


def test_upload_continues_after_one_archive_push_fails(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    roots_file = tmp_path / "upload-roots.json"
    roots_file.write_text(
        json.dumps(
            {
                "archives": {
                    "broken": "/nix/store/broken-archive",
                    "tools": "/nix/store/tools-archive",
                    "vm": "/nix/store/vm-archive",
                },
                "reusable": ["/nix/store/guest-system", "/nix/store/kernel", "/nix/store/missing"],
                "markers": {
                    "broken": "/nix/store/broken-marker",
                    "tools": "/nix/store/tools-marker",
                    "vm": "/nix/store/vm-marker",
                },
            }
        )
    )
    local = {
        "/nix/store/broken-archive",
        "/nix/store/broken-marker",
        "/nix/store/tools-archive",
        "/nix/store/tools-marker",
        "/nix/store/vm-archive",
        "/nix/store/vm-marker",
        "/nix/store/guest-system",
        "/nix/store/kernel",
    }
    monkeypatch.setattr(nix_images, "_store_has", local.__contains__)
    monkeypatch.setenv("ATTIC_TOKEN", "test-token")
    pushed: list[str] = []

    def run(args: list[str], **kwargs: object) -> subprocess.CompletedProcess[str]:
        if args[:2] == ["attic", "push"]:
            root = str(kwargs["input"]).strip()
            pushed.append(root)
            if root == "/nix/store/broken-archive":
                raise subprocess.CalledProcessError(1, args)
        return subprocess.CompletedProcess(args, 0)

    monkeypatch.setattr(nix_images.subprocess, "run", run)

    with pytest.raises(RuntimeError, match="broken image archive"):
        nix_images.upload_cache_roots(roots_file)

    assert pushed == [
        "/nix/store/broken-archive",
        "/nix/store/tools-archive",
        "/nix/store/tools-marker",
        "/nix/store/vm-archive",
        "/nix/store/vm-marker",
        "/nix/store/guest-system\n/nix/store/kernel",
    ]


def test_empty_upload_roots_do_not_install_or_log_in(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    roots_file = tmp_path / "upload-roots.json"
    roots_file.write_text(json.dumps({"archives": {}, "reusable": [], "markers": {}}))
    monkeypatch.setattr(nix_images, "_store_has", lambda _: False)
    monkeypatch.setattr(
        nix_images.subprocess, "run", lambda *_args, **_kwargs: pytest.fail("empty roots invoked a subprocess")
    )

    nix_images.upload_cache_roots(roots_file)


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
