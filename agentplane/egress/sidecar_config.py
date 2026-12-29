"""Constants shared by the Agentplane egress sidecar's settings producers and Pod wiring.

The settings schema is `agentplane/egress/sidecar/config.proto`.
"""

from pathlib import Path

CONTAINER_NAME = "egress-sidecar"
# The Go runtime reads the YAML file this variable names and nothing else: no per-setting env variables and no flags.
CONFIG_FILE_ENV = "AGENTPLANE_EGRESS_SIDECAR_CONFIG_FILE"
# Address the runner container's HTTP(S)_PROXY names.
LISTEN_ADDRESS = "127.0.0.1:3128"
READINESS_PATH = "/readyz"
READINESS_HOST = "0.0.0.0"
READINESS_PORT = 3129
READINESS_LISTEN_ADDRESS = f"{READINESS_HOST}:{READINESS_PORT}"
# Workload-facing port; the sidecar always CONNECTs centrally to postgres.agentplane.invalid:5432.
POSTGRES_LISTEN_PORT = 15432
POSTGRES_LISTEN_ADDRESS = f"127.0.0.1:{POSTGRES_LISTEN_PORT}"
RUNNER_TLS_MOUNT_PATH = "/run/agentplane/environment-runtime-tls"
# The workload CA alone, projected by the Environment Controller beside the runner's credential
# (`EnvironmentRuntimeWorkloadTrustFile` in agentplane/controlplane/environments/internal/controller/environment_runtime_credential.go).
RUNNER_WORKLOAD_TRUST_FILE = Path(RUNNER_TLS_MOUNT_PATH) / "workload-ca.crt"
