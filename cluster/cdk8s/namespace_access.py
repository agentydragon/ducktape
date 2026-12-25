"""Reviewed namespace diagnostics policy, shared by static and managed agents.

An absent namespace grants nothing. LOGS includes metadata. Credential reads and
service-specific exceptions remain separate grants in agent_access_profiles.py.
"""

from enum import StrEnum


class AgentReadable(StrEnum):
    """Descriptive namespace label keys; LOGS includes METADATA."""

    METADATA = "rbac.ducktape.io/agent-readable-metadata"
    LOGS = "rbac.ducktape.io/agent-readable-logs"

    @property
    def levels(self) -> tuple[str, ...]:
        return ("metadata", "logs") if self is AgentReadable.LOGS else ("metadata",)


# `plaid-mcp` is intentionally absent: it contains Plaid-linked private data and
# the Finance-only spend policy, so access uses narrower named roles instead.
NAMESPACE_DIAGNOSTICS = {
    "activitywatch": AgentReadable.LOGS,
    "agent-sandbox-system": AgentReadable.METADATA,
    "agentplane-staging": AgentReadable.LOGS,
    "airlock": AgentReadable.LOGS,
    "authentik": AgentReadable.LOGS,
    "cert-manager": AgentReadable.LOGS,
    "cli-proxy-api": AgentReadable.LOGS,
    "clickhouse": AgentReadable.LOGS,
    "cnpg-system": AgentReadable.LOGS,
    "external-dns": AgentReadable.LOGS,
    "flux-system": AgentReadable.LOGS,
    "gatus": AgentReadable.LOGS,
    "grocy-sf": AgentReadable.LOGS,
    "grocy-vallejo": AgentReadable.LOGS,
    "ha-mcp": AgentReadable.LOGS,
    "haku-gitlab-ci": AgentReadable.LOGS,
    "kyverno": AgentReadable.LOGS,
    "litellm": AgentReadable.LOGS,
    # Only the Langfuse archiver: its logs name S3 keys and sizes, never trace contents.
    "llm-archive": AgentReadable.LOGS,
    "loki": AgentReadable.LOGS,
    "monitoring": AgentReadable.LOGS,
    "nix-cache": AgentReadable.LOGS,
    "node-feature-discovery": AgentReadable.LOGS,
    "nvidia-device-plugin": AgentReadable.LOGS,
    "oci-cache": AgentReadable.LOGS,
    "ollama": AgentReadable.LOGS,
    # The internal.linstor.linbit.com mirror keeps LINSTOR placement rows but no device path or
    # disk state, so a volume that is Bound and attached yet missing on the node is explained only
    # in the satellite and CSI node logs: the refused device creation and the failed mount.
    "piraeus-datastore": AgentReadable.LOGS,
    "proxmox-proxy": AgentReadable.LOGS,
    # Checked 2026-12-16 (Loki, 30d): no credentials; paths are bucket names and hashed/ID object
    # keys. Ad-hoc maintenance Job pods here log whatever their scripts print.
    "seaweedfs": AgentReadable.LOGS,
    "study-casino": AgentReadable.LOGS,
    "tana-mcp": AgentReadable.LOGS,
    # Only the redis-operator: its logs name pods, claims and key counts, never key contents.
    "valkey-system": AgentReadable.LOGS,
}
