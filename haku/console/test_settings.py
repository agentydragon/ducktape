"""Console startup with the mounted catalog and deployment environment."""

import re
from pathlib import Path

import pytest
import pytest_bazel
from pydantic import ValidationError

from haku.console.settings import Settings


@pytest.fixture
def catalog(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    path = tmp_path / "console.yaml"
    path.write_text("access_profiles: [{id: manual}]\ndefault_access_profile_id: manual\nimage_tag: from-file\n")
    monkeypatch.setenv("HAKU_CONSOLE_CONFIG_FILE", str(path))
    monkeypatch.setenv("HAKU_CONSOLE__IMAGE_TAG", "from-env")
    monkeypatch.setenv("HAKU_CONSOLE__HAKU_UI_URL", "https://ui.test")
    monkeypatch.setenv("HAKU_CONSOLE__AUTH_ORIGIN", "https://auth.test")
    monkeypatch.setenv("HAKU_CONSOLE__PUBLIC_BASE_URL", "https://console.test")
    monkeypatch.setenv("HAKU_CONSOLE__DATABASE_URL", "postgresql://db.test/console")
    monkeypatch.setenv("HAKU_CONSOLE__OPERATOR_OIDC__ISSUER", "https://auth.test/console/")
    monkeypatch.setenv("HAKU_CONSOLE__OPERATOR_OIDC__CLIENT_ID", "console")
    monkeypatch.setenv("HAKU_CONSOLE__OPERATOR_OIDC__CLIENT_SECRET", "test-client")
    monkeypatch.setenv("HAKU_CONSOLE__OPERATOR_OIDC__SESSION_SECRET", "test-session")
    monkeypatch.setenv("HAKU_CONSOLE__OPERATOR_IDENTITY__TRUST_DOMAIN", "auth.test/users")
    return path


def test_settings_loads_identity_catalog(catalog: Path) -> None:
    settings = Settings()
    assert settings.access_profiles[0].id == "manual"
    assert settings.default_access_profile_id == "manual"
    assert settings.image_tag == "from-env"
    assert Settings(image_tag="override").image_tag == "override"


def test_settings_rejects_unrecognized_yaml_fields(catalog: Path) -> None:
    with catalog.open("a") as stream:
        stream.write("profile_typo: value\n")
    with pytest.raises(ValidationError, match="profile_typo"):
        Settings()


def test_missing_deploy_config_fails_startup(catalog: Path) -> None:
    catalog.unlink()
    with pytest.raises(RuntimeError, match=re.escape(str(catalog))):
        Settings()


@pytest.mark.parametrize("origin", [None, "https://haku.test/a/path"])
def test_operator_oidc_requires_canonical_public_origin(catalog: Path, origin: str | None) -> None:
    with pytest.raises(ValidationError, match="public_base_url"):
        Settings(public_base_url=origin)


if __name__ == "__main__":
    pytest_bazel.main()
