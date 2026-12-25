"""Install the bundled WebAuthn extension in the container's Chrome profiles."""

import asyncio
import hashlib
import json
import shutil
from pathlib import Path

from cryptography.hazmat.primitives import serialization
from python.runfiles import Runfiles

# The image links just these two Chrome configuration files to writable tmpfs.
_RUNTIME = Path("/tmp/attendant-extension")
_CHROME = "/opt/google/chrome/chrome"


async def install(*, sandbox: bool) -> None:
    source = Runfiles.CreateOrRaise().root() / "ducktape/attendant/webauthn"
    directory = _RUNTIME / "extension"
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    for name in ("manifest.json", "bridge.js"):
        shutil.copyfile(source / name, directory / name)
    # A fresh ID on each service start keeps the package and native host in
    # sync across image upgrades. Chrome removes the previous forced install.
    key = directory.with_suffix(".pem")
    key.unlink(missing_ok=True)
    package = directory.with_suffix(".crx")
    package.unlink(missing_ok=True)
    pack = await asyncio.create_subprocess_exec(
        _CHROME, *([] if sandbox else ["--no-sandbox"]), f"--pack-extension={directory}"
    )
    if await pack.wait():
        raise RuntimeError("Chrome failed to pack the security key extension")
    private = serialization.load_pem_private_key(key.read_bytes(), password=None)
    key.unlink()
    public = private.public_key().public_bytes(
        serialization.Encoding.DER, serialization.PublicFormat.SubjectPublicKeyInfo
    )
    extension = hashlib.sha256(public).hexdigest()[:32].translate(str.maketrans("0123456789abcdef", "abcdefghijklmnop"))
    version = json.loads((directory / "manifest.json").read_text())["version"]
    update = _RUNTIME / "update.xml"
    update.write_text(f"""<?xml version="1.0" encoding="UTF-8"?>
<gupdate xmlns="http://www.google.com/update2/response" protocol="2.0">
<app appid="{extension}"><updatecheck codebase="{package.as_uri()}" version="{version}"/></app>
</gupdate>""")
    (_RUNTIME / "policy.json").write_text(json.dumps({"ExtensionInstallForcelist": [f"{extension};{update.as_uri()}"]}))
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
