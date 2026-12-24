"""Crossplane-owned LiteLLM virtual keys presented by Agentplane's egress proxy."""

from cluster.cdk8s.litellm.endpoint import NAMESPACE
from cluster.cdk8s.secret_ref import SecretRef

CHEAP_EXPERIMENTS_KEY = SecretRef(namespace=NAMESPACE, name="litellm-key-cheap-experiments").key("api-key")
AGENTPLANE_AGENTS_ALL_MODELS_KEY = SecretRef(namespace=NAMESPACE, name="litellm-key-agentplane-agents-all-models").key(
    "api-key"
)
