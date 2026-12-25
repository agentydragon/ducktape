"""Raw quota snapshot shared by the user daemon, CLI and Claude Code status line."""

from pathlib import Path

from platformdirs import user_cache_dir

from dashboard.cache.files import write_snapshot
from dashboard.quota.models import AllQuotas


class QuotaCache:
    def __init__(self, path: Path | None = None) -> None:
        self.path = path or Path(user_cache_dir("aiquota")) / "quotas.json"

    def read(self) -> AllQuotas | None:
        try:
            return AllQuotas.model_validate_json(self.path.read_text())
        except OSError, ValueError:
            return None

    def write(self, quotas: AllQuotas) -> None:
        write_snapshot(self.path, quotas.model_dump_json())
