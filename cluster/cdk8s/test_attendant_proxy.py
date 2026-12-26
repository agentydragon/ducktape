"""Exercise the deployment's nginx rules against a loopback HTTP echo server."""

import http.client
from pathlib import Path

import pytest_bazel
from python.runfiles import Runfiles
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed

from devinfra.oci.oci import load_oci_image
from testing.container_logs import LoggedContainer
from testing.ryuk import load_ryuk_image
from third_party.containers import nginx_unprivileged

_CLIENT = "SyntheticBillingCredentialForTesting"
_FETCH = "SyntheticUpstreamCredentialForTesting"
_ORGS = "/proxy/anthropic/api/organizations"


@retry(stop=stop_after_delay(10), wait=wait_fixed(0.1), retry=retry_if_exception_type(OSError), reraise=True)
def _call(host: str, port: int, path: str, method: str = "GET", token: str = _CLIENT) -> tuple[int, bytes]:
    # Keep the request target as written, including dot segments and duplicate slashes.
    conn = http.client.HTTPConnection(host, port, timeout=3)
    try:
        conn.request(method, path, headers={"Authorization": f"Bearer {token}", "Cookie": "private", "X-User": "user"})
        response = conn.getresponse()
        return response.status, response.read()
    finally:
        conn.close()


def test_billing_proxy(tmp_path: Path) -> None:
    load_ryuk_image()
    image = load_oci_image(nginx_unprivileged.LAYOUT_RLOCATION)
    source = Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s"
    tmp_path.chmod(0o755)
    (tmp_path / "nginx.sh").write_bytes((source / "attendant-nginx.sh").read_bytes())
    template = (source / "attendant-nginx.conf.template").read_text()
    upstream = """
    server {
        listen 127.0.0.1:8080;
        return 418 "$request_method $request_uri|$http_authorization|$http_cookie|$http_x_user";
    }
    """
    (tmp_path / "nginx.conf.template").write_text(template.replace("http {", "http {" + upstream))
    with (
        LoggedContainer(image, test_name="attendant-nginx")
        .with_kwargs(entrypoint=["/bin/sh", "/config/nginx.sh"], user="1000:1000", read_only=True)
        .with_tmpfs_mount("/tmp", "rw,uid=1000,gid=1000,mode=0700")
        .with_volume_mapping(str(tmp_path), "/config", mode="ro")
        .with_env("BILLING_TOKEN", _CLIENT)
        .with_env("FETCH_TOKEN", _FETCH)
        .with_exposed_ports(8081) as nginx
    ):
        host, port = nginx.get_container_host_ip(), int(nginx.get_exposed_port(8081))
        for path in (
            _ORGS,
            _ORGS + "/01234567-89ab-cdef-0123-456789abcdef/prepaid/credits",
            "/proxy/openai/v1/dashboard/billing/credit_grants",
            "/proxy/openai-alt/v1/dashboard/billing/credit_grants",
        ):
            assert _call(host, port, path) == (418, f"GET {path}|Bearer {_FETCH}||".encode())
        for token in ("", _CLIENT.lower(), _FETCH):
            assert _call(host, port, _ORGS, token=token)[0] == 401
        for method in ("HEAD", "POST", "PUT", "DELETE"):
            assert _call(host, port, _ORGS, method)[0] == 403
        for path in (
            _ORGS + "?x=1",
            "/proxy/chatgpt/backend-api/conversations",
            "/proxy/chatgpt/backend-api/conversations?offset=0&limit=1",
            "/proxy/chatgpt/v1/dashboard/billing/credit_grants",
            "/proxy/thrive/api/v1/account/orders",
            "/proxy/thrive/api/v1/account/orders?cur_page=1&page_size=1&reqsource=web",
            _ORGS + "/foo/prepaid/credits",
            _ORGS + "/",
            _ORGS.upper(),
            _ORGS.replace("/api/", "/api//"),
            _ORGS.replace("/api/", "/skip/../api/"),
            _ORGS.replace("/api/", "/%61pi/"),
            _ORGS.replace("/api/", "/api%2F"),
            _ORGS.replace("anthropic", "openai"),
            "/owner",
            "/connections/anthropic/evaluate",
            "/profiles/primary/cdp",
        ):
            assert _call(host, port, path)[0] == 403, path


if __name__ == "__main__":
    pytest_bazel.main()
