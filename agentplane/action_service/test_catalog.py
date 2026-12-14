"""ActionGroup configuration parsing and identifier validation."""

from __future__ import annotations

import pytest
import pytest_bazel
import yaml
from pydantic import TypeAdapter, ValidationError
from python.runfiles import Runfiles

from agentplane.action_service.catalog import EXECUTOR_BINDING_BY_GROUP, ActionGroup, Key, McpExecutorBinding


def _configured_groups() -> dict[str, ActionGroup]:
    return TypeAdapter(dict[Key, ActionGroup]).validate_python(
        yaml.safe_load(
            (
                Runfiles.CreateOrRaise().root()
                / "ducktape/agentplane/action_service/testdata/configured_action_groups.yaml"
            ).read_text()
        )
    )


def test_configured_groups_parse_mcp_executor_binding() -> None:
    groups = _configured_groups()

    assert isinstance(groups["github"].executor, McpExecutorBinding)


@pytest.mark.parametrize(
    "bad_yaml",
    [
        "github.public:\n  title: x\n  description: x\n  executor: {kind: mcp, description: x}\n",
        "Github:\n  title: x\n  description: x\n  executor: {kind: mcp, description: x}\n",
        "github:\n  title: x\n  description: x\n  executor: {kind: mcp, description: x}\n"
        "  actions:\n    Get-File:\n      description: x\n",
    ],
)
def test_group_and_action_keys_must_be_stable_identifiers(bad_yaml: str) -> None:
    with pytest.raises(ValidationError):
        TypeAdapter(dict[Key, ActionGroup]).validate_python(yaml.safe_load(bad_yaml))


@pytest.mark.parametrize(
    ("key", "kind"), [("sessions", "session_dispatcher"), ("environments", "environments"), ("history", "history")]
)
def test_service_executor_binding_is_accepted(key: str, kind: str) -> None:
    group = ActionGroup.model_validate(
        {
            "title": "Sessions",
            "description": "Same-principal Session operations.",
            "executor": {"kind": kind, "description": "Forwards the verified caller."},
        }
    )

    assert isinstance(group.executor, EXECUTOR_BINDING_BY_GROUP[key])
    assert group.executor.kind == kind


if __name__ == "__main__":
    pytest_bazel.main()
