# Git repositories

Use `testing.git_repo.init_git_repo()` to initialize an empty checkout with a
local test identity and signing disabled. Tests that need a custom topology can
run their own clone or bare repo commands through `testing.git_repo.git()`.
It preserves stdout verbatim. Use `testing.git_repo.ref_oid(repo, ref)` to resolve
a single ref (default `HEAD`) without the trailing newline.

# Test TCP and HTTP servers

Use `util.net.listen_tcp()` when a test needs ownership of a listening TCP port, and
`refusing_tcp_endpoint()` when it needs a reliably closed endpoint. Both keep the
bound socket for the whole context and set no address or port reuse options.

For standard-library HTTP fixtures, pass the bound `HTTPServer` or
`ThreadingHTTPServer` to `testing.threaded_http.serve_http_in_thread()`. Its
context runs the server and closes its socket at teardown.

For ASGI tests, `serve_app()` starts the app in a dedicated thread and yields its
ready origin. Use `serve_app_in_loop()` when the app shares loop-bound test
resources, or `serve_app_sync()` from synchronous code. Each helper owns its
listener and waits for lifespan startup before yielding.

Use `bind_http_server()` when app construction needs one or more origins first.
The returned `BoundHTTPServer` exposes its cached `origin` and `port`, and can
serve exactly once through `serve()`, `serve_in_loop()`, or `serve_sync()`. A
wildcard bind such as `0.0.0.0` requires `advertised_host` so the origin is
reachable by clients. MCP-specific helpers live in
`mcp_infra.testing.remote_server`: `serve_fastmcp()` yields the streamable HTTP
endpoint with its `/mcp` path, and `as_remote_server()` yields its server spec.

```python
async with serve_app_in_loop(app) as origin:
    await client.get(f"{origin}/healthz")
```

For mutually configured apps, bind both before constructing either one:

```python
with bind_http_server() as idp, bind_http_server() as api:
    idp_app = build_idp(issuer=idp.origin, redirect_uri=f"{api.origin}/callback")
    api_app = build_api(issuer=idp.origin, public_base_url=api.origin)
    async with idp.serve(idp_app), api.serve_in_loop(api_app):
        await exercise_login(api.origin)
```

# OIDC browser sessions

For tests that start after login, `testing.oidc_session.login_cookie` returns the
signed cookie value for the `user` session in `util.oidc_login`. Supply the app's
test secret and identity, and set the cookie under the name the browser uses.
Use `testing.mock_oidc` to exercise the login flow itself.

# Docker tests

When a fixture preloads Testcontainers' cleanup sidecar, use `testing.ryuk.load_ryuk_image()`
before starting a container. It loads the pinned OCI layout under the image tag configured
in Testcontainers.
