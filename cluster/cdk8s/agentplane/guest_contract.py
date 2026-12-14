"""The guest image contracts used by VM configuration and templates."""

from __future__ import annotations

import json
from typing import Any, cast

from python.runfiles import Runfiles

GuestContract = dict[str, Any]


def _load_contract(name: str) -> GuestContract:
    path = Runfiles.CreateOrRaise().root() / f"ducktape/agentplane/env/images/{name}"
    return cast(GuestContract, json.loads(path.read_text(encoding="utf-8")))


KUBEVIRT = _load_contract("vm_guest_contract.json")
FIRECRACKER = _load_contract("firecracker_guest_contract.json")
