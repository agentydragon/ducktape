"""Arguments shared by system scenarios that exercise the Environment Action CLI."""

from __future__ import annotations

import json
import shlex
from typing import Any
from uuid import uuid4

# The environment disk mounts the CLI at this path (agentplane/env/images/BUILD.bazel).
CLI = "/run/agentplane/environment/bin/agentplane"
# The fixture's service groups offer each Action under this profile and an Action Service one.
CALLER_PROFILE = "fixture-caller"


def json_command(*args: str) -> str:
    return shlex.join([CLI, "--json", *args])


def submission(
    group: str, action: str, arguments: dict[str, Any], *, profile: str | None, title: str, wait: bool
) -> list[str]:
    """The `agentplane` arguments that submit one Action request under a fresh key. `profile` is None for an
    unprofiled Action."""
    return [
        "actions",
        "submit",
        f"{group}/{action}",
        *(["--profile", profile] if profile is not None else []),
        "--title",
        title,
        "--arguments",
        json.dumps(arguments),
        "--key",
        str(uuid4()),
        *(["--wait"] if wait else []),
    ]
