"""Shared gRPC metadata used by callers of the Environments Runtime proxy."""

ENVIRONMENT_UID_HEADER = "x-agentplane-environment-uid"
# Proxies older than ENVIRONMENT_UID_HEADER route on these.
# CLEANUP(added 2026-12-15): Drop the SANDBOX_* headers once #24899 lands.
SANDBOX_HEADER = "x-agentplane-sandbox"
SANDBOX_NAMESPACE_HEADER = "x-agentplane-sandbox-namespace"
SANDBOX_UID_HEADER = "x-agentplane-sandbox-uid"
SANDBOX_OWNER_NAMESPACE_HEADER = "x-agentplane-sandbox-owner-namespace"
SANDBOX_OWNER_NAME_HEADER = "x-agentplane-sandbox-owner-name"
INCARNATION_UID_HEADER = "x-agentplane-incarnation-uid"
