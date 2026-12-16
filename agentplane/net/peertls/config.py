"""Stable workload service identities shared across Agentplane clients."""

from typing import Annotated, Final

from pydantic import Field

ACTIONS_URI: Final = "spiffe://agentplane/actions"
APP_URI: Final = "spiffe://agentplane/app"
POLICY_CONTROLLER_URI: Final = "spiffe://agentplane/policy-controller"
CENTRAL_SAMPLER_URI: Final = "spiffe://agentplane/central-sampler"
DOCS_URI: Final = "spiffe://agentplane/docs"
EGRESS_PROXY_URI: Final = "spiffe://agentplane/egress-proxy"
GATEWAY_SESSIONS_URI: Final = "spiffe://agentplane/sessions"
GATEWAY_RUNTIME_PROXY_URI: Final = "spiffe://agentplane/runtime-proxy"
HISTORY_SERVICE_URI: Final = "spiffe://agentplane/history-ingress"
LLM_INGRESS_URI: Final = "spiffe://agentplane/llm-ingress"
MCP_EDGE_URI: Final = "spiffe://agentplane/mcp-edge"
NOTIFICATIONS_URI: Final = "spiffe://agentplane/notifications"
SESSION_DISPATCHER_URI: Final = "spiffe://agentplane/session-dispatcher"
SANDBOX_CONTROLLER_URI: Final = "spiffe://agentplane/sandbox-controller"
CROSSPLANE_PROVIDER_AGENTPLANE_URI: Final = "spiffe://agentplane/crossplane-provider-agentplane"


# Service IDs never use the agent Identity workload grammar.
type ServiceSPIFFEID = Annotated[
    str,
    Field(
        pattern=r"^spiffe://agentplane/(app|docs|mcp-edge|sessions|runtime-proxy|environments|runner-gateway|sandbox-controller|egress-proxy|history-ingress|notifications|llm-ingress|session-dispatcher|actions|policy-controller|central-sampler|crossplane-provider-agentplane|system-test-runtime-proxy-reader)$"
    ),
]
