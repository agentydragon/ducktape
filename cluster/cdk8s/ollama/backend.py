"""Manual selection of the GPU workload on Wyrm2. Regenerate manifests after changing it."""

from enum import StrEnum

NAMESPACE = "ollama"


class Backend(StrEnum):
    TABBYAPI = "tabbyapi"
    BASALT = "basalt"


WYRM2_BACKEND = Backend.BASALT

BASALT_PORT = 8080
BASALT_API_BASE = f"http://{Backend.BASALT}.{NAMESPACE}.svc:{BASALT_PORT}/v1"
