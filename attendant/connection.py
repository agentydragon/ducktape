"""One managed extension tab. Bind each read to the observed document and account."""

import json
from pathlib import Path

from pydantic import ValidationError

from attendant.config import ConnectionConfig, Observation, Preferences, ProviderConfig
from attendant.webauthn.relay import KeyRelay


class Connection:
    def __init__(
        self,
        name: str,
        config: ConnectionConfig,
        provider: ProviderConfig,
        preferences: Preferences,
        path: Path,
        relay: KeyRelay,
    ):
        self.name = name
        self.config = config
        self.provider = provider
        self.source = provider.module.read_text()
        # Refuse oversized inputs before launching Chrome. Exceeding its
        # native port limit disconnects every connection on this profile.
        if len(json.dumps([self.source, str(provider.url)])) > 1024 * 1024 - 1024:
            raise ValueError(f"Provider {config.provider} exceeds the native messaging budget")
        self.preferences = preferences
        self.path = path
        self.relay = relay
        self.state = "starting"
        self.account: str | None = None
        self.metadata: dict[str, object] = {}
        self.generation = 0
        self.document: str | None = None

    @property
    def enabled(self) -> bool:
        return self.preferences.enabled.get(self.name, self.config.enabled)

    def is_ready(self) -> float:
        return float(self.enabled and self.state == "ready" and self.relay.connected.is_set())

    def status(self) -> dict[str, object]:
        return {
            "profile": self.config.profile,
            "enabled": self.enabled,
            "state": self.state if self.enabled else "disabled",
            "account": self.account,
            "expected": self.config.account_id,
            "metadata": self.metadata,
        }

    def configure(self) -> None:
        self.generation += 1
        self.state = "starting"
        self.document = None
        self.account = None
        self.metadata = {}
        if self.relay.scripts_allowed is None:
            return
        enabled = self.enabled and self.relay.scripts_allowed
        if self.enabled and not enabled:
            self.state = "permission_required"
        self.relay.notify(
            "configure",
            name=self.name,
            source=self.source if enabled else None,
            url=str(self.provider.url),
            enabled=enabled,
            generation=self.generation,
            timeout=self.config.timeout_seconds * 1000,
        )

    def control_provider(self, action: str) -> None:
        if action != "retry":
            pending = self.preferences.model_copy(deep=True)
            pending.enabled[self.name] = action == "enable"
            pending.save(self.path)
            self.preferences.enabled = pending.enabled
        self.configure()

    def observe(self, event: dict[str, object]) -> None:
        if not self.enabled or event.get("generation") != self.generation:
            return
        document = event.get("document")
        self.document = document if isinstance(document, str) else None
        self.account = None
        self.metadata = {}
        value = event.get("value")
        if isinstance(value, dict) and value.get("state") == "starting":
            self.state = "starting"
            return
        self.state = "integration_error"
        if not self.document:
            return
        try:
            observation = Observation.model_validate(value)
        except ValidationError:
            return
        # Display-only data is independent of readiness and account checks.
        if isinstance(value, dict) and isinstance(value.get("metadata"), dict):
            self.metadata = value["metadata"]
        self.account = observation.account_id
        self.state = observation.state
        expected = self.config.account_id
        if self.state == "ready" and expected is not None and self.account != expected:
            self.state = "account_mismatch"

    async def read(self, path: str) -> dict[str, str]:
        if not self.is_ready() or not self.document:
            return {"error": "not_ready"}
        identity = self.generation, self.document, self.account
        try:
            result = await self.relay.request(
                "read",
                deadline_seconds=self.config.timeout_seconds,
                name=self.name,
                generation=self.generation,
                document=self.document,
                input={
                    "account": self.account,
                    "timeout": self.config.timeout_seconds * 1000,
                    "path": path,
                    "apiBase": str(self.provider.api_base),
                },
            )
        except ConnectionError, TimeoutError:
            return {"error": "outcome_unknown"}
        if not self.is_ready() or identity != (self.generation, self.document, self.account):
            return {"error": "session_changed"}
        # Only expose known failures. Page data must not become arbitrary metric labels.
        if "error" in result:
            if result["error"] in ("session_changed", "result_too_large", "javascript_error"):
                return {"error": result["error"]}
            return {"error": "invalid_result"}
        if not isinstance(result.get("json"), str):
            return {"error": "invalid_result"}
        return {"json": result["json"]}
