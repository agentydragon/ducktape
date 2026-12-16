"""The Go egress sidecar's shared platform gRPC listener; its schema is `PlatformRoutes` in
`agentplane/egress/sidecar/config.proto`."""

PLATFORM_ROUTES_PORT = 3130
PLATFORM_ROUTES_LISTEN_ADDRESS = f"127.0.0.1:{PLATFORM_ROUTES_PORT}"
