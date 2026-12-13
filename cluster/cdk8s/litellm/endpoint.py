"""The cluster LiteLLM proxy that serves API clients."""

from cluster.cdk8s.service_ref import Port, ServiceRef

NAMESPACE = "litellm"
NAME = "litellm"
SERVICE = ServiceRef.for_app(namespace=NAMESPACE, name=NAME, port=Port(name="http", number=4000))
API_BASE = f"http://{SERVICE.authority}"
