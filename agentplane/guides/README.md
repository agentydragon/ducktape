# Agentplane guides

The deployment serves these public workflow guides and the Action, Egress and Notification guide
sources with the pinned unprivileged nginx image. The deployment renders their contents into a
ConfigMap; the server has no database or credentials. `/index.md` links the families and
`/platform.md` holds shared operating guidance. Deployment-specific addresses and Session instructions
remain in the injected Session prompt.

Environments use the first-party HTTP origin in `AGENTPLANE_DOCS_URL`: their sidecar establishes
server-verified TLS through the egress proxy without presenting a client certificate to the docs server. MCP Edge uses the internal plaintext port.
`agentplane guide` and MCP `get_guide()` both default to `/index.md`. Copy any listed path directly:
`agentplane guide /actions/recovery.md` and `get_guide(path="/actions/recovery.md")` read the
same file. JSON results contain `path` and `markdown`. A service outage makes these reads unavailable; the Session
prompt and MCP initialization retain a short bootstrap. Live policy and Action schemas remain in
their respective services.

The server is deployed with the other Agentplane resources. On rollback, restore the old CLI and
MCP images and their settings before removing the service; older binaries retain their embedded
guides. During rollout, previously created Environments need their runtime and tool images refreshed
before their CLI and proxy configuration use the new service.
