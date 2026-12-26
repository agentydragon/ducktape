"""Install the browser controller and WebAuthn extension in the container's Chrome profiles."""

import asyncio
import hashlib
import html
import json
import shutil
from pathlib import Path

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from python.runfiles import Runfiles

from attendant.config import Config

# The image links just these two Chrome configuration files to writable tmpfs.
_RUNTIME = Path("/tmp/attendant-extension")
_CHROME = "/opt/google/chrome/chrome"


def _prepare(config: Config, directory: Path) -> dict[str, object]:
    source = Runfiles.CreateOrRaise().root() / "ducktape/attendant/webauthn"
    if directory.exists():
        shutil.rmtree(directory)
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    for name in ("bridge.js", "controller.js", "page.js"):
        shutil.copyfile(source / name, directory / name)
    manifest: dict[str, object] = json.loads((source / "manifest.json").read_text())
    hosts = set()
    for name, provider in config.providers.items():
        hosts.add(f"{provider.url.scheme}://{provider.url.host}/*")
        login = provider.login_url or provider.url
        (directory / f"login-{name}.html").write_text(f"""<!doctype html>
<meta charset="utf-8"><title>Sign in</title>
<style>body{{margin:0}}a{{display:grid;place-items:center;height:100vh;background:#182333;color:white;font:26px system-ui}}</style>
<a href="{html.escape(str(login))}" rel="noreferrer">Continue to {html.escape(str(login.host))}</a>""")
    manifest["host_permissions"] = sorted(hosts)
    return manifest


def _signing_key(identity: Path) -> Path:
    # Chrome keys user-script consent by extension ID. Keep the key outside
    # the browser profiles so deleting one profile cannot rotate it for others.
    identity.mkdir(mode=0o700, parents=True, exist_ok=True)
    key = identity / "key.pem"
    if not key.exists():
        if (identity / "revision.json").exists():
            raise RuntimeError("Missing Attendant extension signing key")
        private_key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
        temporary = identity / "new.pem"
        temporary.write_bytes(
            private_key.private_bytes(
                serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption()
            )
        )
        temporary.chmod(0o600)
        temporary.replace(key)

    return key


async def _package(config: Config, key: Path, *, sandbox: bool) -> tuple[Path, str]:
    directory = _RUNTIME / "extension"
    manifest = _prepare(config, directory)
    # Chrome upgrades a stable ID only to a higher version. Include changes
    # to host permissions and login links, even on an image rollback.
    digest = hashlib.sha256(json.dumps(manifest, sort_keys=True).encode())
    for file in sorted(directory.iterdir()):
        digest.update(file.name.encode())
        digest.update(file.read_bytes())
    revision = key.parent / "revision.json"
    saved = json.loads(revision.read_bytes()) if revision.exists() else {}
    cached = key.parent / "extension.crx"
    if saved.get("digest") == digest.hexdigest() and cached.exists():
        return cached, str(saved["version"])
    number = saved.get("number", 0) + 1
    major, minor = divmod(number, 65536)
    version = f"1.{major}.{minor}"
    manifest["version"] = version
    (directory / "manifest.json").write_text(json.dumps(manifest))
    package = directory.with_suffix(".crx")
    package.unlink(missing_ok=True)
    pack = await asyncio.create_subprocess_exec(
        _CHROME, *([] if sandbox else ["--no-sandbox"]), f"--pack-extension={directory}", f"--pack-extension-key={key}"
    )
    if await pack.wait():
        raise RuntimeError("Chrome failed to pack the security key extension")
    temporary = cached.with_suffix(".tmp")
    shutil.copyfile(package, temporary)
    temporary.replace(cached)
    temporary = revision.with_suffix(".tmp")
    temporary.write_text(json.dumps({"number": number, "version": version, "digest": digest.hexdigest()}))
    temporary.replace(revision)
    return cached, version


async def install(config: Config, state_dir: Path, *, sandbox: bool) -> None:
    key = _signing_key(state_dir / ".extension")
    package, version = await _package(config, key, sandbox=sandbox)
    private = serialization.load_pem_private_key(key.read_bytes(), password=None)
    public = private.public_key().public_bytes(
        serialization.Encoding.DER, serialization.PublicFormat.SubjectPublicKeyInfo
    )
    extension = hashlib.sha256(public).hexdigest()[:32].translate(str.maketrans("0123456789abcdef", "abcdefghijklmnop"))
    update = _RUNTIME / "update.xml"
    update.write_text(f"""<?xml version="1.0" encoding="UTF-8"?>
<gupdate xmlns="http://www.google.com/update2/response" protocol="2.0">
<app appid="{extension}"><updatecheck codebase="{package.as_uri()}" version="{version}"/></app>
</gupdate>""")
    # The install URL alone only bootstraps fresh profiles. Require this
    # package before an existing profile can run the controller.
    policy = {
        "installation_mode": "force_installed",
        "update_url": update.as_uri(),
        "override_update_url": True,
        "minimum_version_required": version,
    }
    (_RUNTIME / "policy.json").write_text(json.dumps({"ExtensionSettings": {extension: policy}}))
    (_RUNTIME / "host.json").write_text(
        json.dumps(
            {
                "name": "works.allegedly.attendant",
                "description": "Attendant desktop security key",
                "type": "stdio",
                "path": "/usr/local/bin/attendant-native",
                "allowed_origins": [f"chrome-extension://{extension}/"],
            }
        )
    )
