import textwrap
import tomllib

import pytest_bazel
from python.runfiles import Runfiles

from nix.home.codex import merge


def test_main_prints_unmanaged_toml_and_preserves_live_only_config(tmp_path, monkeypatch, capsys) -> None:
    base = tmp_path / "config.nix-base.toml"
    live = tmp_path / "config.toml"
    runfiles_root = Runfiles.CreateOrRaise().root()
    base.write_text((runfiles_root / "ducktape/nix/home/codex/testdata/nix-base.toml").read_text())
    live.write_text((runfiles_root / "ducktape/nix/home/codex/testdata/live.toml").read_text())
    monkeypatch.setenv("BASE", str(base))
    monkeypatch.setenv("LIVE", str(live))

    merge.main()

    captured = capsys.readouterr()
    assert captured.err == textwrap.dedent(
        """\
        codex config merge: preserved unmanaged live config TOML:
        [features]
        manual_feature = true

        [profiles.openai]
        local_note = "keep"

        [profiles.scratch]
        model = "local"

        [projects."/repo"]
        trust_level = "trusted"
        """
    )

    result = tomllib.loads(live.read_text())
    assert result["approval_policy"] == "on-request"
    assert result["features"] == {"managed_feature": True, "manual_feature": True}
    assert result["profiles"]["openai"]["model"] == "gpt-5.1-codex"
    assert result["profiles"]["openai"]["local_note"] == "keep"
    assert result["profiles"]["scratch"]["model"] == "local"
    assert result["projects"]["/repo"]["trust_level"] == "trusted"


def test_deep_merge_adds_base_only_table_beside_live_entries() -> None:
    live = {"live_scalar": "live-value", "shared": {"live_only": {"key": "live-value"}}}
    base = {"shared": {"base_only": {"nested": {"key": "base-value"}}}}

    assert merge.deep_merge(live, base) == {
        "live_scalar": "live-value",
        "shared": {"live_only": {"key": "live-value"}, "base_only": {"nested": {"key": "base-value"}}},
    }


if __name__ == "__main__":
    pytest_bazel.main()
