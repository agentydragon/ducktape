"""The exact-Environment handle that test clients accept."""

# gazelle:include_dep @pypi//protobuf

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.proto import identity_pb2

# Both carry the Environment's `name` and `uid`; clients address it by UID.
type EnvironmentRef = identity_pb2.EnvironmentTarget | environment_service_pb2.EnvironmentDescriptor
