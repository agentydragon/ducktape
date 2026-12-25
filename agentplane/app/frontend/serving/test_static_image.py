from __future__ import annotations

import re

import httpx
import pytest_bazel
from tenacity import Retrying, retry_if_exception_type, stop_after_delay, wait_fixed
from testcontainers.core.container import DockerContainer

from agentplane.app.frontend.serving.testing.image import LAYOUT_RLOCATION
from devinfra.oci.oci import load_oci_image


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


def test_static_image_serves_compressed_assets_with_content_validators() -> None:
    container = DockerContainer(load_oci_image(LAYOUT_RLOCATION)).with_exposed_ports(8080)
    container.with_tmpfs_mount("/tmp", "rw,noexec,nosuid,size=16m,uid=1000,gid=1000,mode=0700").with_kwargs(
        read_only=True
    )

    with container:
        base_url = f"http://{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"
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
            assert served.headers["cache-control"] == "public, max-age=31536000, immutable", chunk

        # A tab left open across a deploy may ask for a chunk the new image lacks; that 404 must not stick.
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
        assert "proxy_pass" not in nginx_config


if __name__ == "__main__":
    pytest_bazel.main()
