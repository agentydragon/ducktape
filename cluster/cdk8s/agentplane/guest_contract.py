"""The KubeVirt guest image contract used by VM configuration and templates."""

from __future__ import annotations

import json
from typing import Any, cast

from python.runfiles import Runfiles

_PATH = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/env/images/vm_guest_contract.json"
KUBEVIRT = cast(dict[str, Any], json.loads(_PATH.read_text(encoding="utf-8")))
