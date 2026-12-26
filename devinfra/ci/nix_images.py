"""Select, build, verify and publish the Nix-built images of `.github/workflows/nix-images.yml`.

One runner builds every selected image in a single `nix build`, so the closure they share
(`tools.nix`, the NixOS guest, nixpkgs-master pins) is built once. An image is *verified* once it
built and passed its smoke test; `build` records that as a marker store path in Attic, a text file
naming the image's output path. A later run whose image evaluates to the same output finds the
marker and skips it: an unchanged closure has nothing left to test. Only the marker can say so —
the output alone may have been uploaded by a run whose smoke test then failed.

Standard library only: GitHub Actions runs this as bare `python3 -m` before Nix is installed.
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import subprocess
import time
import urllib.error
import urllib.request
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from devinfra.ci.image_registry import Registry, registry_digest, repo_for
from devinfra.ci.push_image import pinned_tag
from devinfra.oci.crane import Crane

CONFIG = Path(__file__).with_name("nix_images.json")
WORKFLOW = "nix-images.yml"
# The workflow's build job `name:`, which wait_for_build looks for.
BUILD_JOB = "Build & verify"
CACHE_URL = "https://cache.allegedly.works/main"
_SYSTEM = "x86_64-linux"
# An image's own declaration of what it is built from (cpap/gateway/container-disk.nix). When the
# newest publish carries the same value, the image is not pushed, even if its bytes differ.
SOURCE_LABEL = "works.allegedly.nix-source"
# A single fixed tag per repository keeps this hint bounded. Its config labels bind the Nix
# output path to the exact image manifest digest that was current at `latest` when recorded.
OUTPUT_METADATA_TAG = "nix-output"
OUTPUT_PATH_LABEL = "works.allegedly.nix-output-path"
OUTPUT_MANIFEST_LABEL = "works.allegedly.nix-output-manifest"


@dataclass(frozen=True)
class Image:
    attr: str
    repository: str
    paths: tuple[str, ...]
    smoke: str | None
    nixos_guest: str | None = None
    nixos_image: str | None = None


def load_images() -> dict[str, Image]:
    config = json.loads(CONFIG.read_text())
    common = tuple(config["common_paths"])
    guest = common + tuple(config["nixos_guest_paths"])
    return {
        attr: Image(
            attr=attr,
            repository=repo_for(spec["name"], Registry.GITLAB),
            paths=(guest if spec.get("nixos_guest") else common) + tuple(spec["paths"]),
            smoke=spec["smoke"],
            nixos_guest=spec.get("nixos_guest"),
            nixos_image=spec.get("nixos_image"),
        )
        for attr, spec in config["images"].items()
    }


def _git(*args: str) -> str:
    return subprocess.check_output(["git", *args], text=True)


def changed_images(images: dict[str, Image], base: str | None, head: str) -> list[str]:
    """Images with an input path changed between `base` and `head`; all of them without a base."""
    if base is None:
        return sorted(images)
    return sorted(
        attr
        for attr, image in images.items()
        if _git("diff", "--name-only", base, head, "--", *(f":(glob){p}" for p in image.paths)).strip()
    )


def _json_output(*args: str) -> dict[str, Any]:
    """Read stdout as JSON and leave diagnostics on the CI runner's stderr."""
    result: dict[str, Any] = json.loads(subprocess.check_output(args))
    return result


def _gh_api(path: str) -> dict[str, Any]:
    return _json_output("gh", "api", path)


def last_published_commit(repository: str) -> str | None:
    """Head commit of this workflow's newest successful devel push run, or None if none succeeded.

    Diff from the last successful push so the next run retries changes from cancelled
    runs and partial publishes. Each image already at its target version skips the push.
    """
    runs = _gh_api(
        f"repos/{repository}/actions/workflows/{WORKFLOW}/runs?branch=devel&event=push&status=success&per_page=1"
    )["workflow_runs"]
    if not runs:
        return None
    sha: str = runs[0]["head_sha"]
    _git("fetch", "--quiet", "--depth=1", "origin", sha)
    return sha


def wait_for_build(repository: str, sha: str, max_wait: datetime.timedelta) -> None:
    """Block until the build job of this push's run of this workflow finishes, or `max_wait` passes.

    nix-attic-push calls this so it substitutes the closure this workflow is building rather than
    building it again alongside. Both runs are created when the push is processed, before either job
    starts, so no run here means this workflow was not triggered. `max_wait` bounds the wait for a
    cold build whose long tail (the firecracker kernel) nothing else shares.
    """
    deadline = datetime.datetime.now(datetime.UTC) + max_wait
    for run in _gh_api(f"repos/{repository}/actions/workflows/{WORKFLOW}/runs?head_sha={sha}&event=push")[
        "workflow_runs"
    ]:
        while datetime.datetime.now(datetime.UTC) < deadline:
            if _gh_api(f"repos/{repository}/actions/runs/{run['id']}")["status"] == "completed":
                break
            jobs = _gh_api(f"repos/{repository}/actions/runs/{run['id']}/jobs")["jobs"]
            if any(j["name"] == BUILD_JOB and j["status"] == "completed" for j in jobs):
                break
            print(f"waiting for {run['html_url']}")
            time.sleep(60)
        else:
            print(f"stopped waiting for {run['html_url']} after {max_wait}")


def marker_path(attr: str, out_path: str, *, write: bool = False) -> str:
    """Only materialize the marker after verification."""
    return subprocess.check_output(
        [
            "nix-instantiate",
            "--eval",
            *(["--read-write-mode"] if write else []),
            "--raw",
            "--expr",
            '{ content }: builtins.toFile "nix-image-verified" content',
            "--argstr",
            "content",
            f"verified {attr} {out_path}\n",
        ],
        text=True,
    )


def in_cache(store_path: str) -> bool:
    name = store_path.removeprefix("/nix/store/").split("-", 1)[0]
    request = urllib.request.Request(
        f"{CACHE_URL}/{name}.narinfo", headers={"Authorization": f"Bearer {os.environ['ATTIC_TOKEN']}"}
    )
    try:
        with urllib.request.urlopen(request):
            return True
    except urllib.error.HTTPError as e:
        if e.code == 404:
            return False
        raise


def out_paths(attrs: list[str]) -> dict[str, str]:
    apply = "p: { " + " ".join(f'"{a}" = p."{a}".outPath;' for a in attrs) + " }"
    return _json_output("nix", "eval", "--json", f".#packages.{_SYSTEM}", "--apply", apply)


def guest_cache_paths(images: dict[str, Image], attrs: list[str]) -> dict[str, list[str]]:
    """Evaluate reusable guest roots together without realizing them."""
    entries = []
    for attr in attrs:
        image = images[attr]
        if image.nixos_guest is None:
            continue
        config = f'guests."{image.nixos_guest}".config'
        if image.nixos_image is not None:
            config += f'.system.build.images."{image.nixos_image}".passthru.config'
        entries.append(
            f'"{attr}" = let config = {config}; kernel = config.boot.kernelPackages.kernel; in {{ '
            "system = config.system.build.toplevel.outPath; "
            "kernel = kernel.outPath; kernel_dev = builtins.toString kernel.dev; };"
        )
    if not entries:
        return {}
    paths = _json_output(
        "nix", "eval", "--json", ".#nixosConfigurations", "--apply", "guests: { " + " ".join(entries) + " }"
    )
    return {attr: [paths[attr][key] for key in ("system", "kernel", "kernel_dev")] for attr in paths}


def _store_has(path: str) -> bool:
    return subprocess.run(["nix", "path-info", path], capture_output=True, check=False).returncode == 0


def _write_upload_roots(path: Path, archives: dict[str, str], reusable: set[str], markers: dict[str, str]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(f"{path.suffix}.tmp")
    temporary.write_text(
        json.dumps({"archives": archives, "reusable": sorted(reusable), "markers": markers}, indent=2) + "\n"
    )
    temporary.replace(path)


def build(images: dict[str, Image], attrs: list[str], upload_roots_file: Path | None = None) -> None:
    """Build, smoke-test and mark every image in `attrs` not already verified; raise if any failed."""
    markers: dict[str, str] = {}
    if upload_roots_file is not None:
        _write_upload_roots(upload_roots_file, {}, set(), markers)
    outs = out_paths(attrs)
    # A marker can outlive its image after an interrupted or failed cache upload. Require both
    # roots to exist in Attic before skipping the build and its smoke test.
    todo = [a for a in attrs if not (in_cache(marker_path(a, outs[a])) and in_cache(outs[a]))]
    for attr in sorted(set(attrs) - set(todo)):
        print(f"{attr}: {outs[attr]} already verified")
    if not todo:
        return
    guest_paths = guest_cache_paths(images, todo)
    archives = {attr: outs[attr] for attr in todo}
    reusable = {path for roots in guest_paths.values() for path in roots}
    if upload_roots_file is not None:
        _write_upload_roots(upload_roots_file, archives, reusable, markers)
    # --keep-going: one broken image must not withhold the others from publishing. Nix reports
    # failure log tails by default; don't stream successful derivations' full compiler output.
    subprocess.run(["nix", "build", "--keep-going", "--no-link", *(f".#{a}" for a in todo)], check=False)
    failed = []
    for attr in todo:
        out = outs[attr]
        if not _store_has(out):
            failed.append(f"{attr}: build failed")
            continue
        smoke = images[attr].smoke
        if smoke is not None:
            result = Path("result")
            result.unlink(missing_ok=True)
            result.symlink_to(out)
            if subprocess.run(["bash", smoke], check=False).returncode != 0:
                failed.append(f"{attr}: smoke test {smoke} failed")
                continue
        marker = marker_path(attr, out, write=True)
        if upload_roots_file is not None:
            markers[attr] = marker
            _write_upload_roots(upload_roots_file, archives, reusable, markers)
        print(f"{attr}: {out} verified")
    if failed:
        raise RuntimeError("; ".join(failed))


def upload_cache_roots(upload_roots_file: Path) -> None:
    """Upload available image archives and their markers, then reusable guest dependencies."""
    if not upload_roots_file.is_file():
        print("Nix image build did not prepare cache roots; nothing to upload")
        return
    roots = json.loads(upload_roots_file.read_text())
    archives: dict[str, str] = roots["archives"]
    markers: dict[str, str] = roots["markers"]
    reusable: list[str] = roots["reusable"]

    local_archives = {attr: path for attr, path in archives.items() if _store_has(path)}
    local_markers = {attr: path for attr, path in markers.items() if attr in local_archives and _store_has(path)}
    local_reusable = sorted({path for path in reusable if _store_has(path)})
    omitted = (
        len(archives) - len(local_archives) + len(markers) - len(local_markers) + len(reusable) - len(local_reusable)
    )
    if omitted:
        print(f"{omitted} image cache roots are not present in the local store and will be skipped")
    if not local_archives and not local_reusable:
        print("No local Nix image cache roots to upload")
        return

    subprocess.run(["nix", "profile", "install", "nixpkgs#attic-client"], check=True)
    login = subprocess.run(
        ["attic", "login", "ducktape", "https://cache.allegedly.works", os.environ["ATTIC_TOKEN"]], check=False
    )
    if login.returncode:
        raise RuntimeError(f"attic login failed with exit code {login.returncode}")

    failures = []

    def push(label: str, paths: list[str]) -> bool:
        print(f"Uploading {label}")
        try:
            subprocess.run(
                ["attic", "push", "--jobs", "1", "--stdin", "ducktape:main"],
                input="".join(f"{path}\n" for path in paths),
                text=True,
                check=True,
            )
        except subprocess.CalledProcessError as error:
            failures.append(f"{label}: attic push exited {error.returncode}")
            return False
        return True

    for attr, archive in sorted(local_archives.items()):
        if not push(f"{attr} image archive", [archive]):
            continue
        marker = local_markers.get(attr)
        if marker is not None:
            push(f"{attr} verification marker", [marker])

    if local_reusable:
        push("reusable NixOS guest and kernel closures", local_reusable)
    if failures:
        raise RuntimeError("; ".join(failures))


def _identity(ref: str) -> tuple[str | None, str]:
    """(source label, config digest) of an image reference.

    The config digest, not the manifest digest: the config (layer diff IDs included) is copied
    verbatim from the archive, while the manifest depends on how skopeo compressed the layers.
    """
    return (
        _json_output("skopeo", "inspect", "--config", ref)["config"].get("Labels", {}).get(SOURCE_LABEL),
        _json_output("skopeo", "inspect", "--raw", ref)["config"]["digest"],
    )


def matching_published_manifest(crane: Crane, archive: str, repository: str) -> str | None:
    """Return the exact `latest` manifest digest if it matches the archive identity."""
    manifest = registry_digest(crane, repository)
    if manifest is None:
        return None
    local_label, local_config = _identity(archive)
    remote_label, remote_config = _identity(f"docker://{repository}@{manifest}")
    if local_config == remote_config or (local_label is not None and local_label == remote_label):
        return manifest
    return None


def output_is_latest(crane: Crane, repository: str, out_path: str) -> bool:
    """Whether one registry metadata tag binds `out_path` to the current `latest` digest.

    Resolve `latest` on both sides of reading the immutable metadata manifest. This makes an
    update during the lookup a cache miss; a missing or stale hint always takes the archive path.
    """
    latest_before = registry_digest(crane, repository)
    if latest_before is None:
        return False
    metadata = crane.digest_or_none(f"{repository}:{OUTPUT_METADATA_TAG}")
    if metadata is None:
        return False
    metadata_config = _json_output("skopeo", "inspect", "--config", f"docker://{repository}@{metadata}").get(
        "config", {}
    )
    labels = metadata_config.get("Labels") if isinstance(metadata_config, dict) else None
    if not isinstance(labels, dict):
        return False
    latest_after = registry_digest(crane, repository)
    return (
        latest_before == latest_after
        and labels.get(OUTPUT_PATH_LABEL) == out_path
        and labels.get(OUTPUT_MANIFEST_LABEL) == latest_before
    )


def record_output_metadata(repository: str, out_path: str, manifest_digest: str) -> None:
    """Bind the output path to an exact published manifest under one bounded registry tag."""
    subprocess.run(
        [
            "crane",
            "mutate",
            "--label",
            f"{OUTPUT_PATH_LABEL}={out_path}",
            "--label",
            f"{OUTPUT_MANIFEST_LABEL}={manifest_digest}",
            "--tag",
            f"{repository}:{OUTPUT_METADATA_TAG}",
            f"{repository}@{manifest_digest}",
        ],
        check=True,
    )


def publish(image: Image, sha: str) -> None:
    """Push the verified image as a pinned tag and `latest`, unless its output is already there."""
    out = out_paths([image.attr])[image.attr]
    if not in_cache(marker_path(image.attr, out)):
        raise RuntimeError(f"{image.attr}: {out} was not verified (its build or smoke test failed)")
    crane = Crane()
    summary = Path(os.environ["GITHUB_STEP_SUMMARY"])
    if output_is_latest(crane, image.repository, out):
        with summary.open("a") as f:
            f.write(f"{image.repository}:latest already holds verified output {out}; not building or pushing\n")
        return
    subprocess.run(["nix", "build", f".#{image.attr}", "--out-link", "result"], check=True)
    archive = f"docker-archive:{Path('result').resolve()}"
    if manifest := matching_published_manifest(crane, archive, image.repository):
        record_output_metadata(image.repository, out, manifest)
        with summary.open("a") as f:
            f.write(f"{image.repository}:latest already holds {out}; not pushing image\n")
        return
    tag = pinned_tag(datetime.datetime.now(datetime.UTC), sha)
    pinned = f"docker://{image.repository}:{tag}"
    subprocess.run(["skopeo", "copy", "--insecure-policy", archive, pinned], check=True)
    subprocess.run(["skopeo", "copy", "--insecure-policy", pinned, f"docker://{image.repository}:latest"], check=True)
    pinned_digest = crane.digest(f"{image.repository}:{tag}")
    latest_digest = registry_digest(crane, image.repository)
    if latest_digest == pinned_digest:
        record_output_metadata(image.repository, out, pinned_digest)
    with summary.open("a") as f:
        f.write(f"pushed `{pinned.removeprefix('docker://')}` ({out})\n")


def _write_output(name: str, value: object) -> None:
    with Path(os.environ["GITHUB_OUTPUT"]).open("a") as f:
        f.write(f"{name}={json.dumps(value)}\n")


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    select = sub.add_parser("select", help="write the images whose inputs changed to $GITHUB_OUTPUT `images`")
    select.add_argument("--event", required=True)
    select.add_argument("--repository", required=True)
    build_cmd = sub.add_parser("build")
    build_cmd.add_argument("--images", required=True, type=json.loads, help="JSON list of flake attrs")
    build_cmd.add_argument("--upload-roots-file", type=Path)
    upload_cmd = sub.add_parser("upload-cache", help="upload locally available image cache roots")
    upload_cmd.add_argument("--roots-file", required=True, type=Path)
    publish_cmd = sub.add_parser("publish")
    publish_cmd.add_argument("--image", required=True)
    publish_cmd.add_argument("--sha", required=True)
    wait_cmd = sub.add_parser("wait-build", help="wait for this commit's build job, if this workflow runs")
    wait_cmd.add_argument("--repository", required=True)
    wait_cmd.add_argument("--sha", required=True)
    wait_cmd.add_argument("--max-minutes", required=True, type=int)
    args = parser.parse_args(argv)

    images = load_images()
    match args.command:
        case "select":
            match args.event:
                case "pull_request" | "pull_request_target":
                    # The checkout is GitHub's merge commit: its first parent is the base.
                    base: str | None = "HEAD^1"
                case "push":
                    base = last_published_commit(args.repository)
                case "workflow_dispatch":
                    base = None
                case _:
                    raise ValueError(f"unexpected {args.event=}")
            _write_output("images", changed_images(images, base, "HEAD"))
        case "build":
            build(images, args.images, args.upload_roots_file)
        case "upload-cache":
            upload_cache_roots(args.roots_file)
        case "publish":
            publish(images[args.image], args.sha)
        case "wait-build":
            wait_for_build(args.repository, args.sha, datetime.timedelta(minutes=args.max_minutes))


if __name__ == "__main__":
    main()
