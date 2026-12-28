"""App Environment routes against the real Environment reconciler."""

from uuid import uuid4

import httpx
import pytest_bazel
from google.protobuf.json_format import ParseDict

from agentplane.app.testing.connect import rpc
from agentplane.app.testing.replication_process import GatewayAccess
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.environments.testing.controller_site import ControllerSite, reconciled_site

__all__ = ["reconciled_site"]

# gazelle:include_dep //agentplane/app/testing:integration_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures",)


async def test_go_app_creates_a_sandbox_and_rejects_invalid_create_requests(
    http: httpx.AsyncClient, sandbox: ControllerSite, gateway_access: GatewayAccess
) -> None:
    record = await gateway_access.policy_controller.create_identity("route-identity", "Environment API test identity")
    response = await rpc(
        http,
        "environments",
        "CreateEnvironment",
        {
            "name": "created",
            "template": sandbox.template,
            "harnessStoreUid": await sandbox.create_volume(),
            "actingIdentityUid": record.identity.uid,
        },
    )
    assert response.status_code == 200, response.text
    assert response.json()["name"] == "created"
    assert response.json()["uid"]
    target = ParseDict(response.json(), environment_service_pb2.CreateEnvironmentResponse())
    await sandbox.run_pod(target)
    target_request = {"environmentUid": target.uid}
    created_response = await rpc(http, "environments", "GetEnvironment", target_request)
    assert created_response.status_code == 200, created_response.text
    created = ParseDict(created_response.json(), environment_service_pb2.GetEnvironmentResponse()).environment
    assert (created.name, created.uid) == (target.name, target.uid)
    assert created.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_RUNNING
    assert created.kubernetes_diagnostics.HasField("pod")
    assert created.configuration.wake_on_send is False

    # The Environment names an Identity created separately, and the browser-facing ProtoJSON
    # descriptor carries that name through the existing GetEnvironment route.
    assert created_response.json()["environment"]["identityName"] == "route-identity"
    assert created.HasField("identity_name")
    assert created.identity_name == "route-identity"
    assert created.identity_uid == record.identity.uid

    missing = await rpc(http, "environments", "GetEnvironment", {"environmentUid": str(uuid4())})
    assert missing.status_code == 404

    wake = await rpc(http, "environments", "SetEnvironmentWakeOnSend", {**target_request, "wakeOnSend": True})
    assert wake.status_code == 200, wake.text
    assert (
        ParseDict(
            (await rpc(http, "environments", "GetEnvironment", target_request)).json(),
            environment_service_pb2.GetEnvironmentResponse(),
        ).environment.configuration.wake_on_send
        is True
    )
    stale = await rpc(http, "environments", "DeleteEnvironment", {"environmentUid": str(uuid4())})
    assert stale.status_code == 404, stale.text
    assert (await rpc(http, "environments", "GetEnvironment", target_request)).status_code == 200
    pending = await rpc(http, "environments", "DeleteEnvironment", target_request)
    assert pending.status_code == 400, pending.text
    assert pending.json()["code"] == "failed_precondition"  # still running
    assert (await rpc(http, "environments", "GetEnvironment", target_request)).status_code == 200
    suspended = await rpc(http, "environments", "SuspendEnvironment", target_request)
    assert suspended.status_code == 200, suspended.text
    await sandbox.wait_suspended(target.uid)
    deleted = await rpc(http, "environments", "DeleteEnvironment", target_request)
    assert deleted.status_code == 200, deleted.text
    await sandbox.wait_removed(target)
    assert (await rpc(http, "environments", "GetEnvironment", target_request)).status_code == 404

    invalid = await rpc(
        http,
        "environments",
        "CreateEnvironment",
        {"name": "missing-template", "actingIdentityUid": record.identity.uid},
    )
    assert invalid.status_code == 400


if __name__ == "__main__":
    pytest_bazel.main()
