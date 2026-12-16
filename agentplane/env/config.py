"""Paths of Environment Runtime's file contracts (config.proto), shared by Pod and VM provisioning."""

from pathlib import Path

CONFIG_FILE = "/run/agentplane/config/environment-runtime.json"
LAUNCH_FILE = "/run/agentplane/sandbox/launch.json"
CA_BUNDLE = Path("/run/agentplane/trust/ca-certificates.crt")
JAVA_TRUST_STORE = "/run/agentplane/trust/ca-certificates.p12"
