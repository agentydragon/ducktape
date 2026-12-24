from __future__ import annotations

import re
import textwrap
from pathlib import Path

import httpx
import pytest
import pytest_bazel
from tenacity import Retrying, retry_if_exception_type, stop_after_delay, wait_fixed
from testcontainers.core.container import DockerContainer
from testcontainers.core.network import Network

from agentplane.app.frontend.serving.testing.image import LAYOUT_RLOCATION
from devinfra.oci.oci import load_oci_image

IMMUTABLE = "public, max-age=31536000, immutable"


@pytest.fixture(scope="module")
def static_image() -> str:
    return load_oci_image(LAYOUT_RLOCATION)


def _static_container(image: str) -> DockerContainer:
    container = DockerContainer(image).with_exposed_ports(8080)
    return container.with_tmpfs_mount("/tmp", "rw,noexec,nosuid,size=16m,uid=1000,gid=1000,mode=0700").with_kwargs(
        read_only=True
    )


def _base_url(container: DockerContainer) -> str:
    return f"http://{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"


def _wait_for_nginx(base_url: str) -> httpx.Response:
    for attempt in Retrying(
        stop=stop_after_delay(15),
        wait=wait_fixed(0.1),
        retry=retry_if_exception_type((httpx.TransportError, AssertionError)),
        reraise=True,
    ):
        with attempt:
            response = httpx.get(f"{base_url}/healthz", timeout=1)
            assert response.status_code == 200, f"Agentplane static nginx is not ready: {response.status_code=}"
    return response


def test_static_image_serves_compressed_assets_with_content_validators(static_image: str) -> None:
    with _static_container(static_image) as container:
        base_url = _base_url(container)
        health = _wait_for_nginx(base_url)
        assert health.text == "ok\n"

        def get(path: str, **headers: str) -> httpx.Response:
            return httpx.get(f"{base_url}{path}", headers={"Accept-Encoding": "gzip", **headers}, timeout=2)

        shell = get("/")
        index = get("/index.html")
        assert shell.status_code == index.status_code == 200
        assert shell.text == index.text
        assert 'href="/main.css"' in shell.text
        assert 'src="/main.js"' in shell.text
        # shell/new_version.tsx compares this tag with its own page's to offer a reload.
        assert re.search(r'<meta name="agentplane-build" content="[0-9a-f]{32}" />\s*</head>', shell.text)
        assert shell.headers["etag"] == index.headers["etag"]
        assert shell.headers["cache-control"] == "no-cache"
        # The content ETag is the only validator: Bazel's fixed mtimes would make Last-Modified match every build.
        assert "last-modified" not in shell.headers

        unchanged = get("/", **{"If-None-Match": shell.headers["etag"]})
        assert unchanged.status_code == 304
        assert not unchanged.content
        assert unchanged.headers["etag"] == shell.headers["etag"]
        assert unchanged.headers["cache-control"] == "no-cache"

        etags = {"/index.html": shell.headers["etag"]}
        for path, media_type in (
            ("/main.js", "javascript"),
            ("/main.css", "text/css"),
            ("/favicon.svg", "image/svg+xml"),
            ("/sw.js", "javascript"),
        ):
            asset = get(path)
            assert asset.status_code == 200, path
            assert asset.content
            assert media_type in asset.headers["content-type"], path
            # Revalidated on every load, so a rollout reaches the next page load and sw.js updates push handling.
            assert asset.headers["cache-control"] == "no-cache", path
            assert "accept-encoding" in asset.headers["vary"].lower(), path
            etags[path] = asset.headers["etag"]
        assert len(set(etags.values())) == len(etags)
        # Another file's ETag does not validate this one.
        assert get("/index.html", **{"If-None-Match": etags["/main.js"]}).status_code == 200

        main_js = get("/main.js")
        identity = get("/main.js", **{"Accept-Encoding": "identity"})
        # What Chrome sends.
        brotli_js = get("/main.js", **{"Accept-Encoding": "gzip, deflate, br, zstd"})
        assert main_js.headers["content-encoding"] == "gzip"
        assert brotli_js.headers["content-encoding"] == "br"
        assert get("/main.js", **{"Accept-Encoding": "br;q=0, gzip"}).headers["content-encoding"] == "gzip"
        assert "content-encoding" not in identity.headers
        assert identity.content == main_js.content == brotli_js.content
        assert identity.headers["etag"] == main_js.headers["etag"] == brotli_js.headers["etag"]
        assert "accept-encoding" in brotli_js.headers["vary"].lower()
        assert brotli_js.headers["cache-control"] == "no-cache"

        # Every chunk that index.html loads or main.js imports is served under the prefix the Gateway routes here.
        page_chunks = set(re.findall(r'"/(chunks/[^"]+)"', shell.text))
        imported_chunks = set(re.findall(r"\./(chunks/[\w-]+\.js)", main_js.text))
        assert page_chunks
        assert imported_chunks
        for chunk in page_chunks | imported_chunks:
            served = get(f"/{chunk}")
            assert served.status_code == 200, chunk
            assert ("text/css" if chunk.endswith(".css") else "javascript") in served.headers["content-type"], chunk
            # Content-hashed names: a changed chunk always gets a new URL.
            assert served.headers["cache-control"] == IMMUTABLE, chunk

        # A tab left open across a deploy may ask for a chunk the new image lacks; that 404 must not stick.
        # A lone server's only peer is itself, which answers the forwarded request from its own files.
        for missing_path in ("/missing.js", "/chunks/missing-chunk.js"):
            missing = get(missing_path)
            assert missing.status_code == 404, missing_path
            assert missing.headers["cache-control"] == "no-store", missing_path
            assert "etag" not in missing.headers, missing_path

        api_path = get("/api/threads")
        assert api_path.status_code == 404
        assert api_path.text != shell.text
        assert api_path.headers["cache-control"] == "no-store"

        rendered = container.get_wrapped_container().exec_run(["nginx", "-T"])
        assert rendered.exit_code == 0, rendered.output
        nginx_config = rendered.output.decode()
        # No API proxy: nginx forwards only a missing chunk, and only to the other frontend Pods.
        assert re.findall(r"proxy_pass\s+([^;]+);", nginx_config) == ["http://frontend_peers"]


def _mounted_dir(path: Path, files: dict[str, str]) -> Path:
    path.mkdir()
    for name, text in files.items():
        (path / name).write_text(text)
        (path / name).chmod(0o644)
    # nginx runs as uid 1000.
    path.chmod(0o755)
    return path


def _peers_conf(peer: str) -> str:
    """What a Deployment mounts, naming one peer through Docker's embedded DNS server."""
    return textwrap.dedent(
        f"""\
        upstream frontend_peers {{
            zone frontend_peers 64k;
            resolver 127.0.0.11 valid=1s ipv6=off;
            server {peer}:8080 resolve;
        }}
        """
    )


def test_a_server_fetches_a_missing_chunk_from_its_peer_without_forwarding_it_again(
    static_image: str, tmp_path: Path
) -> None:
    peer_only = "export const servedByPeer = true;\n"
    # The holder stands in for a Pod of another build: it has a chunk the asker lacks.
    holder_chunks = _mounted_dir(tmp_path / "holder-chunks", {"peer-only-test.js": peer_only})
    with Network() as network:
        holder = (
            _static_container(static_image)
            .with_network(network)
            .with_network_aliases("test-peer-holder")
            .with_volume_mapping(
                _mounted_dir(tmp_path / "holder-peers", {"peers.conf": _peers_conf("test-peer-asker")}),
                "/etc/nginx/peers",
                "ro",
            )
            .with_volume_mapping(holder_chunks, "/usr/share/nginx/html/dist/chunks", "ro")
        )
        asker = (
            _static_container(static_image)
            .with_network(network)
            .with_network_aliases("test-peer-asker")
            .with_volume_mapping(
                _mounted_dir(tmp_path / "asker-peers", {"peers.conf": _peers_conf("test-peer-holder")}),
                "/etc/nginx/peers",
                "ro",
            )
        )
        with holder, asker:
            asker_url = _base_url(asker)
            _wait_for_nginx(_base_url(holder))
            _wait_for_nginx(asker_url)

            def get(path: str, **headers: str) -> httpx.Response:
                return httpx.get(f"{asker_url}{path}", headers=headers, timeout=2)

            # nginx resolves its peer just after it starts: until then it has none and answers 502.
            for attempt in Retrying(
                stop=stop_after_delay(5),
                wait=wait_fixed(0.1),
                retry=retry_if_exception_type(AssertionError),
                reraise=True,
            ):
                with attempt:
                    fetched = get("/chunks/peer-only-test.js")
                    assert fetched.status_code == 200, f"{fetched.status_code=}"
            assert fetched.text == peer_only
            assert fetched.headers["cache-control"] == IMMUTABLE
            for missing_path in ("/chunks/missing-chunk.js", "/missing.js"):
                missing = get(missing_path)
                assert missing.status_code == 404, missing_path
                assert missing.headers["cache-control"] == "no-store", missing_path
            # A request that says it was forwarded is answered from the asker's own files.
            assert get("/chunks/peer-only-test.js", **{"X-Agentplane-Chunk-Peer": "1"}).status_code == 404

            for attempt in Retrying(
                stop=stop_after_delay(5),
                wait=wait_fixed(0.1),
                retry=retry_if_exception_type(AssertionError),
                reraise=True,
            ):
                with attempt:
                    holder_log = holder.get_logs()[0].decode()
                    asker_log = asker.get_logs()[0].decode()
                    assert "GET /chunks/missing-chunk.js" in holder_log
            # The asker asked the holder once for each missing chunk, and the holder did not ask back.
            assert holder_log.count("GET /chunks/peer-only-test.js") == 1
            assert holder_log.count("GET /chunks/missing-chunk.js") == 1
            assert asker_log.count("GET /chunks/missing-chunk.js") == 1
            # Only chunks are fetched from peers.
            assert "GET /missing.js" not in holder_log


if __name__ == "__main__":
    pytest_bazel.main()
