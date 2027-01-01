"""Stable identity and addresses for the optional central code-mode sampler."""

from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

NAME = "central-sampler"
HEALTH_PORT = 8081
PORT = 8083
CONFIG_FILE_ENV = "AGENTPLANE_CENTRAL_SAMPLER_CONFIG"
# The Sampler's only database URL source; the settings file has none.
DATABASE_URL_ENV = "AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL"
SUPERVISOR_NAME = "code-mode-supervisor"
SUPERVISOR_HEALTH_PORT = 18080


def service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc-tls", number=PORT))


def pods(namespace: str) -> Pods:
    return service(namespace).pods
