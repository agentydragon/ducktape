"""Addresses and credential references for the personal dashboard."""

from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Port, ServiceRef

NAME = "dashboard"
HOST = "dashboard.allegedly.works"
SERVICE = ServiceRef.for_app(namespace="plaid-mcp", name=NAME, port=Port(name="http", number=8080))
SPEND_READ_BEARER = SecretRef(namespace=SERVICE.pods.namespace, name="dashboard-spend-read-bearer").key("token")
