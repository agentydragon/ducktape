"""Integration-test the provisioner with llama.cpp against local HTTP fixtures."""

from __future__ import annotations

import hashlib
import http.server
import json
import os
import subprocess
import sys
import tempfile
import threading
from pathlib import Path
from typing import ClassVar


class FixtureHandler(http.server.BaseHTTPRequestHandler):
    counts: ClassVar[dict[str, int]] = {}
    range_requests: ClassVar[list[str]] = []
    content = b"GGUF fixture model bytes\n" * 8192
    resume_prefix = 65536

    def do_HEAD(self) -> None:
        self.counts[self.path] = self.counts.get(self.path, 0) + 1
        if self.path == "/missing":
            self.send_error(http.HTTPStatus.NOT_FOUND)
            return
        self.send_response(http.HTTPStatus.OK)
        self.send_header("Accept-Ranges", "bytes")
        self.send_header("Content-Length", str(len(self.content)))
        self.end_headers()

    def do_GET(self) -> None:
        self.counts[self.path] = self.counts.get(self.path, 0) + 1
        requested_range = self.headers.get("Range")
        if requested_range is not None:
            self.range_requests.append(requested_range)
        if self.path == "/missing":
            self.send_error(http.HTTPStatus.NOT_FOUND)
            return
        if self.path == "/resume":
            payload = self.content
            if requested_range is not None:
                start = int(requested_range.removeprefix("bytes=").split("-", maxsplit=1)[0])
                payload = payload[start:]
                self.send_response(http.HTTPStatus.PARTIAL_CONTENT)
                self.send_header("Content-Range", f"bytes {start}-{len(self.content) - 1}/{len(self.content)}")
            else:
                self.send_response(http.HTTPStatus.OK)
            self.send_header("Accept-Ranges", "bytes")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            if requested_range is None:
                # Interrupt the first response after a prefix. llama.cpp should keep
                # its temporary download and resume from the next byte on retry.
                self.wfile.write(payload[: self.resume_prefix])
                self.wfile.flush()
                self.close_connection = True
                return
            self.wfile.write(payload)
            return
        payload = self.content
        self.send_response(http.HTTPStatus.OK)
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, format: str, *args: object) -> None:
        del format, args


def artifact(url: str, content: bytes, *, digest: str | None = None) -> dict[str, object]:
    return {"url": url, "sha256": digest or hashlib.sha256(content).hexdigest(), "size_bytes": len(content)}


def write_manifest(path: Path, artifacts: dict[str, dict[str, object]]) -> None:
    path.write_text(json.dumps({"version": 1, "artifacts": artifacts}))


def run_provisioner(helper: Path, manifest: Path, store: Path) -> subprocess.CompletedProcess[str]:
    env = os.environ.copy()
    for name in ("http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"):
        env.pop(name, None)
    return subprocess.run([helper, manifest, store], check=False, capture_output=True, text=True, env=env)


def require(condition: bool, message: str) -> None:
    if not condition:
        raise AssertionError(message)


def main() -> None:
    helper, manifest = map(Path, sys.argv[1:])
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), FixtureHandler)
    server_thread = threading.Thread(target=server.serve_forever, daemon=True)
    server_thread.start()
    try:
        base_url = f"http://127.0.0.1:{server.server_port}"
        with tempfile.TemporaryDirectory(prefix="rugged-llama-provisioner-") as temp:
            root = Path(temp)
            digest = hashlib.sha256(FixtureHandler.content).hexdigest()
            before = dict(FixtureHandler.counts)

            # A missing or corrupt local checkpoint stays out of the blob store.
            local_store = root / "local-store"
            local_manifest = root / "local-manifest.json"
            local_target = local_store / "blobs" / f"sha256-{digest}"
            local_file = local_store / "import" / "packed.gguf"
            write_manifest(
                local_manifest,
                {"packed": {"local_file": "packed.gguf", "sha256": digest, "size_bytes": len(FixtureHandler.content)}},
            )
            result = run_provisioner(helper, local_manifest, local_store)
            require(result.returncode != 0 and str(local_file) in result.stderr, "missing local import accepted")
            local_file.write_bytes(b"X" * len(FixtureHandler.content))
            result = run_provisioner(helper, local_manifest, local_store)
            require(result.returncode != 0 and not local_target.exists(), "incorrect local import published")
            require(local_file.exists(), "corrupt file lost before inspection")

            # Even a matching symlink must not become a blob.
            local_file.unlink()
            source = root / "outside.gguf"
            source.write_bytes(FixtureHandler.content)
            local_file.symlink_to(source)
            result = run_provisioner(helper, local_manifest, local_store)
            require(result.returncode != 0 and not local_target.exists(), "symlink imported")
            local_file.unlink()
            local_file.write_bytes(FixtureHandler.content)
            inode = local_file.stat().st_ino
            result = run_provisioner(helper, local_manifest, local_store)
            require(result.returncode == 0, f"local import failed: {result.stderr}")
            require(local_target.read_bytes() == FixtureHandler.content, "published bytes differ")
            require(
                not local_file.exists() and local_target.stat().st_ino == inode, "import was not promoted by rename"
            )
            result = run_provisioner(helper, local_manifest, local_store)
            require(result.returncode == 0, "cached local model required a second import")
            require(FixtureHandler.counts == before, "local import used the network")

            # Replay the pinned URL paths with fixture bytes. Bare numbered GGUF URLs
            # make llama.cpp fetch the whole set instead of just the requested shard.
            download_manifest = root / "download-manifest.json"
            for name, pin in json.loads(manifest.read_text())["artifacts"].items():
                if "url" not in pin:
                    continue
                path = pin["url"].removeprefix("https://huggingface.co")
                downloaded = root / name
                write_manifest(download_manifest, {name: artifact(base_url + path, FixtureHandler.content)})
                result = run_provisioner(helper, download_manifest, downloaded)
                require(result.returncode == 0, f"{name}: {result.stderr}")
                require(set(FixtureHandler.counts) == {path}, f"unexpected requests: {FixtureHandler.counts}")
                FixtureHandler.counts.clear()
                target = downloaded / "blobs" / f"sha256-{digest}"
                require(target.read_bytes() == FixtureHandler.content, "downloaded bytes differ")
                require(not list((downloaded / ".staging").glob("*.partial")), "verified partial left in staging")

            # A broken response leaves a llama.cpp temporary file; the retry must
            # request only the remaining bytes and still verify the whole blob.
            resumed_store = root / "resumed-store"
            resumed_manifest = root / "resumed-manifest.json"
            write_manifest(resumed_manifest, {"resume-model": artifact(f"{base_url}/resume", FixtureHandler.content)})
            FixtureHandler.range_requests.clear()
            result = run_provisioner(helper, resumed_manifest, resumed_store)
            require(result.returncode == 0, f"llama.cpp partial resume failed: {result.stderr}")
            resumed_target = resumed_store / "blobs" / f"sha256-{digest}"
            require(resumed_target.read_bytes() == FixtureHandler.content, "resumed bytes differ")
            require(
                any(
                    request.startswith(f"bytes={FixtureHandler.resume_prefix}-")
                    for request in FixtureHandler.range_requests
                ),
                f"llama.cpp did not resume the interrupted transfer: {FixtureHandler.range_requests}",
            )

            # Failures anywhere in the manifest must leave independent imports usable.
            failure_store = root / "failure-store"
            failure_manifest = root / "failure-manifest.json"
            blobs = failure_store / "blobs"
            blobs.mkdir(parents=True)
            cached = blobs / f"sha256-{digest}"
            cached.write_bytes(FixtureHandler.content)
            corrupt = blobs / f"sha256-{'a' * 64}"
            corrupt.write_bytes(b"X" * len(FixtureHandler.content))
            later = failure_store / "import" / "later.gguf"
            later.parent.mkdir()
            later.write_bytes(b"later")
            later_digest = hashlib.sha256(later.read_bytes()).hexdigest()
            write_manifest(
                failure_manifest,
                {
                    "cached": artifact(f"{base_url}/unused", FixtureHandler.content),
                    "corrupt": artifact(f"{base_url}/unused", FixtureHandler.content, digest="a" * 64),
                    "wrong": artifact(f"{base_url}/download", FixtureHandler.content, digest="b" * 64),
                    "unavailable": artifact(f"{base_url}/missing", b"missing fixture"),
                    "absent": {"local_file": "absent.gguf", "sha256": "c" * 64, "size_bytes": 1},
                    "later": {"local_file": later.name, "sha256": later_digest, "size_bytes": later.stat().st_size},
                },
            )
            result = run_provisioner(helper, failure_manifest, failure_store)
            require(result.returncode != 0, "partial provisioning reported success")
            for name in ("corrupt", "wrong", "unavailable", "absent"):
                require(f"Failed: {name}" in result.stderr.splitlines(), f"{name}: {result.stderr}")
            require("/unused" not in FixtureHandler.counts, "cached blob fetched again")
            require(cached.read_bytes() == FixtureHandler.content, "valid cached blob changed")
            require(corrupt.read_bytes() == b"X" * len(FixtureHandler.content), "corrupt blob lost before inspection")
            published = blobs / f"sha256-{later_digest}"
            require(published.read_bytes() == b"later", "earlier failures blocked a valid import")
            require(set(blobs.iterdir()) == {cached, corrupt, published}, "invalid artifact published")

            require(f"Verifying SHA-256: {cached}" in result.stderr, "unchecked cache hit")

            # Retry the successful entries from the failed run without reading either blob.
            write_manifest(
                failure_manifest,
                {
                    "cached": artifact(f"{base_url}/unused", FixtureHandler.content),
                    "later": artifact(f"{base_url}/unused", b"later"),
                },
            )
            result = run_provisioner(helper, failure_manifest, failure_store)
            require(result.returncode == 0 and "Verifying SHA-256" not in result.stderr, "retry rehashed valid blobs")

            # A same-size overwrite with restored mtime must invalidate prior verification.
            previous = cached.stat()
            cached.write_bytes(b"X" * previous.st_size)
            os.utime(cached, ns=(previous.st_atime_ns, previous.st_mtime_ns))
            result = run_provisioner(helper, failure_manifest, failure_store)
            require(result.returncode != 0 and "Failed: cached" in result.stderr, "same-size corruption accepted")
            require("Ready: later" in result.stdout and "/unused" not in FixtureHandler.counts, "retry lost isolation")

            # A complete bad leftover partial is discarded, then replaced by a verified llama.cpp download.
            recovery_store = root / "recovery-store"
            recovery_partial = recovery_store / ".staging" / f"{digest}.partial"
            recovery_partial.parent.mkdir(parents=True)
            recovery_partial.write_bytes(b"x" * len(FixtureHandler.content))
            recovery_manifest = root / "recovery-manifest.json"
            write_manifest(
                recovery_manifest, {"recovery-model": artifact(f"{base_url}/recover", FixtureHandler.content)}
            )
            result = run_provisioner(helper, recovery_manifest, recovery_store)
            require(result.returncode == 0, f"invalid complete partial prevented recovery: {result.stderr}")
            require(
                (recovery_store / "blobs" / f"sha256-{digest}").read_bytes() == FixtureHandler.content,
                "recovered artifact differs",
            )

    finally:
        server.shutdown()
        server.server_close()
        server_thread.join()


if __name__ == "__main__":
    main()
