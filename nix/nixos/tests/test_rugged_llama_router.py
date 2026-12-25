"""Check the rendered llama.cpp presets against the installed manifest and OpenCode provider."""

import configparser
import json
import re
import sys
from pathlib import Path

LITELLM = {
    "rugged-qwen3-4b-instruct-2507-q4_K_M": ("qwen3:4b-instruct-2507-q4_K_M", 32768, 512),
    "rugged-gemma4-e4b": ("gemma4:e4b", 32768, 512),
    "rugged-gemma4-e2b-it-qat-long-128k-b128": ("gemma4:e2b-it-qat-long-128k-b128", 131072, 128),
}
OPENCODE = {
    "minicpm5-15b-160k": ("minicpm5:15b-a2.5b-q4_K_M-160k", 163840),
    "flint11-40b-160k": ("flint:1.1-40b-a2.5b-ud-iq3_xxs-160k", 163840),
    "qwen4-35b-128k": ("qwen4:35b-a3b-ud-iq3_xxs-128k", 139264),
    "muse-glimmer-30b-32k": ("muse-glimmer:1.5-30b-int4-32k", 32768),
    "neutrino2-64k": ("neutrino:2-packed-64k", 65536),
    "qwen3.5-9b-128k": ("qwen3.5:9b-q4_K_M-128k", 139264),
}


def main(preset: Path, manifest: Path, clients: Path) -> None:
    version, sections = preset.read_text().split("\n", 1)
    assert version == "version = 1"
    router = configparser.ConfigParser(default_section="*", interpolation=None)
    router.read_string(sections)
    pins = json.loads(manifest.read_text())
    check_artifacts(router, pins["artifacts"], pins["profiles"])
    check_clients(router, json.loads(clients.read_text()))


def check_artifacts(router: configparser.ConfigParser, artifacts: dict, profiles: dict) -> None:
    assert set(router.sections()) == profiles.keys()

    def blob(key: str) -> Path:
        return Path("/var/lib/rugged-llm/models/blobs") / f"sha256-{artifacts[key]['sha256']}"

    used = set()
    for name, profile in profiles.items():
        section = router[name]
        assert section["alias"] == profile["alias"], name
        assert section["spec-type"] == "none", name
        assert section["load-on-startup"] == "false", name
        model = Path(section["model"])
        used.add(profile["model_artifact"])
        if "second_shard" in profile:
            used.add(profile["second_shard"])
            assert artifacts[profile["second_shard"]]["local_file"] == "q4-00002-of-00002.gguf"
            assert model.name == "model-00001-of-00002.gguf"
            assert model.readlink() == blob(profile["model_artifact"])
            assert model.with_name("model-00002-of-00002.gguf").readlink() == blob(profile["second_shard"])
        else:
            assert model == blob(profile["model_artifact"]), name
        if "projector_artifact" in profile:
            used.add(profile["projector_artifact"])
            assert Path(section["mmproj"]) == blob(profile["projector_artifact"]), name
        else:
            assert "mmproj" not in section, name

    assert used == artifacts.keys()
    assert len(used) == 12
    for key, artifact in artifacts.items():
        digest = artifact["sha256"]
        assert re.fullmatch("[0-9a-f]{64}", digest), key
        assert artifact["size_bytes"] > 0, key
        if "local_file" in artifact:
            assert "url" not in artifact, key
            assert re.fullmatch(r"[a-z0-9.-]+\.gguf", artifact["local_file"]), key
        else:
            url = artifact["url"]
            assert url.endswith(f"/blobs/sha256:{digest}") or re.fullmatch(
                r"https://huggingface\.co/[^/]+/[^/]+/resolve/[0-9a-f]{40}/.+\.gguf", url
            ), key


def check_clients(router: configparser.ConfigParser, data: dict) -> None:
    picker, configured = data["models"], data["configured"]
    assert picker.keys() == OPENCODE.keys()
    assert configured.keys() == {alias for alias, _ in OPENCODE.values()}
    assert set(router.sections()) == LITELLM.keys() | {m["profile"] for m in picker.values()}

    for name, (alias, context, batch) in LITELLM.items():
        section = router[name]
        assert section["alias"] == alias, name
        assert section.getint("ctx-size") == context, name
        assert section.getint("batch-size") == section.getint("ubatch-size") == batch, name
        assert section["cache-type-k"] == section["cache-type-v"] == "f16", name
        assert section["flash-attn"] == section["reasoning"] == "off", name

    for selector, (alias, context) in OPENCODE.items():
        section = router[picker[selector]["profile"]]
        client = configured[alias]
        assert section["alias"] == picker[selector]["id"] == alias, selector
        assert client["limit"]["output"] < client["limit"]["context"] == context
        assert section.getint("ctx-size") == context, selector
        assert client["capabilities"]["tools"], selector
        reasoning = selector != "minicpm5-15b-160k"
        assert client["capabilities"]["reasoning"]["supported"] == reasoning, selector
        if reasoning:
            assert client["compatibility"]["reasoningField"] == "reasoning_content", selector
        kv = "f16" if selector == "neutrino2-64k" else "q4_0"
        assert section["cache-type-k"] == section["cache-type-v"] == kv, selector
        assert section["load-mode"] == "dio", selector
        assert section["flash-attn"] == "on", selector
        assert section["fit"] == "off", selector
        batch = 256 if selector == "qwen3.5-9b-128k" else 512
        assert section.getint("batch-size") == section.getint("ubatch-size") == batch, selector

    qwen = router["rugged-qwen35-9b-128k"]
    assert qwen["reasoning"] == "on"
    assert qwen["chat-template-file"].endswith("-rugged-qwen35-9b.jinja")
    flint = router["rugged-flint11-40b-160k"]
    assert flint["warmup"] == "false"
    assert flint["cache-ram"] == "0"
    assert flint["ctx-checkpoints"] == "4"
    assert flint["reasoning"] == "auto"
    assert [flint[key] for key in ("temp", "top-p", "top-k", "min-p")] == ["1.0", "0.95", "20", "0"]
    qwen4 = router["rugged-qwen4-35b-128k"]
    assert qwen4["lazy-mode"] == "on"
    assert qwen4["override-tensor"] == "per_layer_token_embd=CPU"
    assert router["rugged-neutrino2-64k"]["reasoning-budget"] == "4096"


if __name__ == "__main__":
    main(*map(Path, sys.argv[1:]))
