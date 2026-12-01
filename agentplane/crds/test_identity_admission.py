"""Exercise the Identity schema through Kubernetes admission."""

import pytest_bazel

from agentplane.testing.crd_admission import crd_namespace


async def test_identity_admission() -> None:
    async with crd_namespace("identity-admission") as namespace:
        identities = namespace.kind("identities", "Identity")
        await identities.create("test-agent", {"description": "Test agent"})
        for spec in ({}, {"description": ""}):
            await identities.rejects_create(spec)


if __name__ == "__main__":
    pytest_bazel.main()
