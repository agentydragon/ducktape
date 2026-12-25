"""Raw quota snapshot shared by the user daemon and CLI."""

import json
from dataclasses import dataclass
from pathlib import Path

from platformdirs import user_cache_dir

from dashboard.aiquota.models import AllQuotas
from dashboard.cache.files import timestamp, write_snapshot


@dataclass(frozen=True)
class CachedQuotas:
    quotas: AllQuotas
    received_at: float


class QuotaCache:
    def __init__(self, path: Path | None = None) -> None:
        self.path = path or Path(user_cache_dir("aiquota")) / "quotas.json"

    def read(self) -> CachedQuotas | None:
        try:
            data = json.loads(self.path.read_bytes())
            quotas = AllQuotas.model_validate(data)
        except OSError, ValueError:
            return None
        return CachedQuotas(quotas, timestamp(data.get("received_at")))

    def write(self, quotas: AllQuotas, *, received_at: float = 0) -> None:
        data = {**quotas.model_dump(mode="json"), "received_at": received_at}
        write_snapshot(self.path, json.dumps(data, separators=(",", ":")))
