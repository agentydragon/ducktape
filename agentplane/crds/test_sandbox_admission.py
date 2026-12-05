"""Exercise the generated Sandbox and template schemas through Kubernetes admission, including CEL.

The template rules sit on `SandboxTemplateSpec`, which the Crossplane provider's `EnvironmentTemplate` CRD
embeds as `spec.forProvider`.
"""

from dataclasses import dataclass
from pathlib import Path
from typing import Any

import pytest
import pytest_bazel
import yaml
from python.runfiles import Runfiles

from agentplane.testing.crd_admission import CrdAdmission, crd_namespace

NAMESPACE = "sandbox-admission"
_ENVIRONMENT_TEMPLATE_CRD = (
    "ducktape/cluster/providers/agentplane/apis/v1alpha1/environmenttemplates.agentplane.m.allegedly.works.yaml"
)


def _template_spec(*, pod: bool = False, vm: bool = True, firecracker: bool = False) -> dict[str, Any]:
    spec: dict[str, Any] = {"stateVolume": {"name": "state", "claim": {}, "layout": {"type": "DirectoryTree"}}}
    if pod:
        spec["pod"] = {}
    if vm:
        spec["vm"] = {}
    if firecracker:
        spec["firecracker"] = {
            "pod": {"metadata": {"labels": {"retained": "yes"}}},
            "bootImage": "example.invalid/boot:v1",
            "runnerImage": "example.invalid/runner:v1",
            "vcpuCount": 2,
            "memoryMiB": 2048,
        }
        spec["stateVolume"]["layout"] = {"type": "RawDiskImage", "filesystem": "ext4"}
        spec["workspaceVolume"] = {
            "name": "workspace",
            "claim": {"volumeMode": "Filesystem"},
            "layout": {"type": "RawDiskImage", "filesystem": "ext4"},
        }
    return spec


async def _create(kind: CrdAdmission, name: str, spec: dict[str, Any], valid: bool) -> dict[str, Any] | None:
    if not valid:
        await kind.rejects_create(spec, name)
        return None
    return await kind.create(name, spec)


@dataclass(frozen=True)
class _Templates:
    """`EnvironmentTemplate` declarations, written with a template spec as `spec.forProvider`."""

    kind: CrdAdmission

    async def create(self, name: str, spec: dict[str, Any]) -> dict[str, Any]:
        created: dict[str, Any] = (await self.kind.create(name, {"forProvider": spec}))["spec"]["forProvider"]
        return created

    async def check(self, name: str, spec: dict[str, Any], valid: bool) -> dict[str, Any] | None:
        created = await _create(self.kind, name, {"forProvider": spec}, valid)
        return None if created is None else created["spec"]["forProvider"]


@pytest.fixture
def environment_template_crd(runfiles: Runfiles) -> dict[str, Any]:
    path = runfiles.Rlocation(_ENVIRONMENT_TEMPLATE_CRD)
    assert path is not None
    crd: dict[str, Any] = yaml.safe_load(Path(path).read_text())
    return crd


async def test_template_cel_relationships_and_opaque_fields(environment_template_crd: dict[str, Any]) -> None:
    async with crd_namespace(NAMESPACE) as namespace:
        await namespace.install(environment_template_crd)
        templates = _Templates(
            namespace.kind(
                "environmenttemplates", "EnvironmentTemplate", group=environment_template_crd["spec"]["group"]
            )
        )
        for index, (pod, vm, firecracker) in enumerate(
            [
                (False, False, False),
                (True, False, False),
                (False, True, False),
                (False, False, True),
                (True, True, False),
                (True, False, True),
                (False, True, True),
                (True, True, True),
            ]
        ):
            spec = _template_spec(pod=pod, vm=vm, firecracker=firecracker)
            created = await templates.check(f"kind-{index}", spec, sum((pod, vm, firecracker)) == 1)
            if firecracker and created is not None:
                assert created["firecracker"]["pod"] == spec["firecracker"]["pod"]

        for index, (state, fc_workspace_layout, valid) in enumerate(
            [
                ({"type": "DirectoryTree"}, None, False),
                ({"type": "RawDiskImage", "filesystem": "ext4"}, {"type": "DirectoryTree"}, False),
                ({"type": "RawDiskImage", "filesystem": "ext4"}, {"type": "RawDiskImage", "filesystem": "ext4"}, True),
                (
                    {"type": "RawDiskImage", "filesystem": "ext4"},
                    {"type": "BlockFilesystem", "filesystem": "ext4"},
                    True,
                ),
            ]
        ):
            spec = _template_spec(vm=False, firecracker=True)
            spec["stateVolume"]["layout"] = state
            if fc_workspace_layout is not None:
                fc_mode = "Block" if fc_workspace_layout["type"] == "BlockFilesystem" else "Filesystem"
                spec["workspaceVolume"] = {
                    "name": "workspace",
                    "claim": {"volumeMode": fc_mode},
                    "layout": fc_workspace_layout,
                }
            await templates.check(f"firecracker-layout-{index}", spec, valid)

        no_workspace = _template_spec(vm=False, firecracker=True)
        del no_workspace["workspaceVolume"]
        await templates.check("firecracker-no-workspace", no_workspace, False)

        workspace_cases: list[tuple[dict[str, str], str | None, bool]] = [
            ({"type": "DirectoryTree"}, None, True),
            ({"type": "DirectoryTree"}, "Filesystem", True),
            ({"type": "DirectoryTree", "filesystem": "ext4"}, None, False),
            ({"type": "DirectoryTree"}, "Block", False),
            ({"type": "RawDiskImage", "filesystem": "ext4"}, None, True),
            ({"type": "RawDiskImage", "filesystem": "ext4"}, "Filesystem", True),
            ({"type": "RawDiskImage"}, None, False),
            ({"type": "RawDiskImage", "filesystem": "ext4"}, "Block", False),
            ({"type": "BlockFilesystem", "filesystem": "ext4"}, "Block", True),
            ({"type": "BlockFilesystem", "filesystem": "ext4"}, None, False),
            ({"type": "BlockFilesystem", "filesystem": "ext4"}, "Filesystem", False),
        ]
        for index, (layout, mode, valid) in enumerate(workspace_cases):
            spec = _template_spec()
            workspace: dict[str, Any] = {"name": "workspace", "claim": {} if mode is None else {"volumeMode": mode}}
            workspace["layout"] = layout
            spec["workspaceVolume"] = workspace
            await templates.check(f"workspace-{index}", spec, valid)

        for index, (layout, valid) in enumerate(
            [
                ({"type": "DirectoryTree"}, True),
                ({"type": "DirectoryTree", "filesystem": "ext4"}, False),
                ({"type": "RawDiskImage", "filesystem": "ext4"}, False),
            ]
        ):
            spec = _template_spec()
            spec["stateVolume"]["layout"] = layout
            await templates.check(f"state-{index}", spec, valid)

        pod_workspace = _template_spec(pod=True, vm=False)
        pod_workspace["workspaceVolume"] = {
            "name": "workspace",
            "claim": {},
            "layout": {"type": "RawDiskImage", "filesystem": "ext4"},
        }
        await templates.check("pod-disk-workspace", pod_workspace, False)

        opaque_spec = _template_spec(pod=True, vm=False)
        opaque_spec["pod"] = {"metadata": {"labels": {"retained": "yes"}}}
        opaque_spec["stateVolume"]["claim"] = {"resources": {"requests": {"storage": "1Gi"}}}
        opaque = await templates.create("opaque", opaque_spec)
        assert opaque["pod"] == opaque_spec["pod"]
        assert opaque["stateVolume"]["claim"] == opaque_spec["stateVolume"]["claim"]

        opaque_spec["workspaceVolume"] = {
            "name": "workspace",
            "claim": {"resources": {"requests": {"storage": "2Gi"}}},
            "layout": {"type": "DirectoryTree"},
        }
        opaque_workspace = await templates.create("opaque-workspace", opaque_spec)
        assert opaque_workspace["workspaceVolume"]["claim"] == opaque_spec["workspaceVolume"]["claim"]


async def test_sandbox_cel_rules() -> None:
    async with crd_namespace(NAMESPACE) as namespace:
        sandboxes = namespace.kind("sandboxes", "Sandbox")

        # The controller records Firecracker's raw state layout through the status subresource.
        for index, (layout, valid) in enumerate(
            [
                ({"type": "DirectoryTree"}, True),
                ({"type": "RawDiskImage", "filesystem": "ext4"}, True),
                ({"type": "DirectoryTree", "filesystem": "ext4"}, False),
                ({"type": "RawDiskImage"}, False),
                ({"type": "RawDiskImage", "filesystem": "xfs"}, False),
                ({"type": "BlockFilesystem", "filesystem": "ext4"}, False),
            ]
        ):
            bound = await sandboxes.create(f"state-binding-{index}", {"template": "test-template"})
            state_status = {"volumes": {"state": {"name": "state", "uid": "state-uid", "layout": layout}}}
            if valid:
                accepted = await sandboxes.replace_status(bound, state_status)
                assert accepted["status"]["volumes"]["state"]["layout"] == layout
            else:
                await sandboxes.rejects_status(bound, state_status)

        sandbox = await sandboxes.create("suspension", {"template": "test-template"})
        await sandboxes.rejects_status(sandbox, {"suspendedBy": "Idle"})
        current = await sandboxes.replace_status(sandbox, {"suspendedBy": "Idle", "suspendedAtWakeGeneration": 0})

        status_cases: list[tuple[dict[str, Any], bool]] = [
            ({"suspendedBy": "Requested"}, True),
            ({"idleSuspendBlockers": [{"reason": "ExecutorRelay"}]}, True),
            ({"suspendedBy": "Requested", "suspendedAtWakeGeneration": 0}, False),
            ({"suspendedAtWakeGeneration": 0}, False),
            ({"suspendedBy": "Unrecognised"}, False),
        ]
        for status, valid in status_cases:
            if valid:
                current = await sandboxes.replace_status(current, status)
            else:
                await sandboxes.rejects_status(current, status)

        for index, (idle_suspend_after, valid) in enumerate(
            [("30m", True), ("1h30m0s", True), ("1m", True), ("59s", False), ("0s", False), ("soon", False)]
        ):
            await _create(
                sandboxes, f"idle-{index}", {"template": "test-template", "idleSuspendAfter": idle_suspend_after}, valid
            )


async def test_identity_changes_only_while_nothing_runs() -> None:
    async with crd_namespace(NAMESPACE) as namespace:
        sandboxes = namespace.kind("sandboxes", "Sandbox")
        sandbox = await sandboxes.create("bound", {"template": "template"})

        first: dict[str, Any] = {"template": "template", "identity": {"name": "first"}}
        second: dict[str, Any] = {"template": "template", "identity": {"name": "second"}}
        # Never reconciled: nothing has run.
        sandbox = await sandboxes.replace_spec(sandbox, first)

        sandbox = await sandboxes.replace_status(sandbox, {"operatingMode": "Running"})
        unbound: dict[str, Any] = {"template": "template"}
        for spec in [second, unbound]:
            await sandboxes.rejects_spec(sandbox, spec)
        sandbox = await sandboxes.replace_spec(sandbox, {**first, "running": True})
        assert sandbox["spec"]["identity"] == first["identity"]

        sandbox = await sandboxes.replace_status(
            sandbox, {"operatingMode": "Suspended", "suspendedBy": "Requested", "stopStage": "Quiescing"}
        )
        await sandboxes.rejects_spec(sandbox, second)

        sandbox = await sandboxes.replace_status(
            sandbox, {"operatingMode": "Suspended", "suspendedBy": "Requested", "stopStage": "Stopped"}
        )
        sandbox = await sandboxes.replace_spec(sandbox, second)
        assert sandbox["spec"]["identity"] == second["identity"]
        assert "identity" not in (await sandboxes.replace_spec(sandbox, unbound))["spec"]


if __name__ == "__main__":
    pytest_bazel.main()
