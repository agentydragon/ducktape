"""Cluster endpoints for Wyrm2 inference."""

NAMESPACE = "ollama"
BASALT_NAME = "basalt"
BASALT_PORT = 8080
BASALT_API_BASE = f"http://{BASALT_NAME}.{NAMESPACE}.svc:{BASALT_PORT}/v1"
