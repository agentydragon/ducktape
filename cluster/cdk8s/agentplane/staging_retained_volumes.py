"""The retained Volume pair for the staging MCP Pod canary."""

from agentplane_m_volume_crds.works.allegedly.m.agentplane import (
    Volume,
    VolumeSpec,
    VolumeSpecForProvider,
    VolumeSpecForProviderLayout,
    VolumeSpecForProviderPurpose,
)
from cdk8s import ApiObjectMetadata
from constructs import Construct

from cluster.cdk8s.agentplane.actions_staging_policies import CLAUDE_AI

# Pin the backend UID of the ssd-local StoragePool; a replacement pool must be reviewed.
_POOL_UID = "c86c0430-222e-46ed-9362-72897f68952e"


def add_claude_ai_volume_pair(
    scope: Construct, namespace: str, *, workspace_bytes: int, harness_store_bytes: int
) -> None:
    owner_uid = str(CLAUDE_AI.require_identity_uid())
    for name, uid, purpose, size in (
        (
            "claude-ai-workspace",
            "1f036243-3a86-490f-b1a0-b92f89b0d62b",
            VolumeSpecForProviderPurpose.WORKSPACE,
            workspace_bytes,
        ),
        (
            "claude-ai-harness-store",
            "f86460fb-cf25-4f13-8cdf-81fd07de9425",
            VolumeSpecForProviderPurpose.HARNESS_STORE,
            harness_store_bytes,
        ),
    ):
        Volume(
            scope,
            f"volume-{name}",
            metadata=ApiObjectMetadata(name=name, namespace=namespace),
            spec=VolumeSpec(
                for_provider=VolumeSpecForProvider(
                    uid=uid,
                    pool_uid=_POOL_UID,
                    identity_uid=owner_uid,
                    capacity_bytes=size,
                    purpose=purpose,
                    layout=VolumeSpecForProviderLayout.DIRECTORY_TREE,
                )
            ),
        )
