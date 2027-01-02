# Agentplane guides

The deployment renders these public workflow guides and the Action, Egress and Notification guides
into a ConfigMap. DocsService serves them over gRPC using its `docs` workload SVID. It reads Identity
and workload credential records from PolicyService to admit callers. The Deployment stays unready
until its Identity cache is current. `/index.md` links the families and `/platform.md` holds shared
operating guidance. Deployment-specific addresses remain in the injected Session prompt.

Both gRPC and the legacy HTTP listeners read the same files. Existing Environment CLIs use
`AGENTPLANE_DOCS_URL`: the sidecar verifies the server's SVID through the egress proxy without
presenting a client certificate. Older MCP Edge replicas use the internal plaintext HTTP port.
The CLI and MCP guide tools default to `/index.md`; pass any listed path unchanged to read that page.
Live policy and Action schemas remain in their respective services.

Keep the legacy listeners until no running Environment has a CLI that reads `AGENTPLANE_DOCS_URL`
and no deployed MCP Edge replica reads guides over HTTP. To roll back DocsService to nginx, first
restore the CLI and MCP Edge callers to versions and settings that use the legacy endpoints.
