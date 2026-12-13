"""Smoke-test the Bazel dev launcher and the assets it serves."""

import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest_bazel

from props.frontend.dev_server_testing import dev_server
from testing.threaded_http import serve_http_in_thread


class BackendHandler(BaseHTTPRequestHandler):
    def do_POST(self) -> None:
        body = self.rfile.read(int(self.headers["Content-Length"]))
        response = json.dumps(
            {"path": self.path, "authorization": self.headers["Authorization"], "body": body.decode()}
        ).encode()
        self.send_response(201)
        self.send_header("Content-Type", "application/json")
        self.send_header("Set-Cookie", "props_session=test; HttpOnly")
        self.end_headers()
        self.wfile.write(response)

    def do_GET(self) -> None:
        self.send_response(401)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps({"path": self.path, "cookie": self.headers["Cookie"]}).encode())


def test_serves_built_frontend() -> None:
    with dev_server("/", "--frontend-only") as (client, index):
        assert 'src="/dist/main.js"' in index.text
        assert 'href="/dist/main.css"' in index.text
        assert "createRoot" in client.get("/dist/main.js").raise_for_status().text
        assert ".text-green-600" in client.get("/dist/main.css").raise_for_status().text

        with serve_http_in_thread(ThreadingHTTPServer(("127.0.0.1", 8000), BackendHandler)):
            response = client.post(
                "/api/runs/validation?split=train",
                content=b'{"example":1}',
                headers={"Authorization": "Bearer test", "Content-Type": "application/json"},
            )
            assert response.status_code == 201
            assert response.headers["Set-Cookie"] == "props_session=test; HttpOnly"
            assert response.json() == {
                "path": "/api/runs/validation?split=train",
                "authorization": "Bearer test",
                "body": '{"example":1}',
            }

            response = client.get("/auth/me", headers={"Cookie": "session=test"})
            assert response.status_code == 401
            assert response.json() == {"path": "/auth/me", "cookie": "session=test"}

        assert client.get("/api/stats/overview").status_code == 502


if __name__ == "__main__":
    pytest_bazel.main()
