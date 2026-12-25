"""Private Plaid Spend policy published by the finance-agent GitOps repository."""

from cluster.cdk8s.secret_ref import SecretRef

POLICY_SOURCE = SecretRef(namespace="finance-spend-config", name="plaid-spend-policy")
FINANCE_CONFIG_READER = "plaid-spend-finance-config-reader"
