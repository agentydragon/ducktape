"""Environment identity changes through Chromium, the Gateway and EnvironmentService's stopped-state rule."""

from typing import cast

import pytest_bazel
from playwright.async_api import expect

from agentplane.app.testing.connect import procedure
from agentplane.app.testing.replication_process import GatewayAccess
from agentplane.app.testing.thread_browser import BrowserApp
from agentplane.controlplane.environments.testing.sandboxcluster.kubernetes import SandboxCluster
from agentplane.controlplane.environments.v1 import environment_service_pb2
from testing.frontend_visual.capture import VisualPage


async def test_environment_identity_change_obeys_real_gateway_and_the_stopped_state_rule(
    review_view: VisualPage, browser_app: BrowserApp, sandbox: SandboxCluster, gateway_access: GatewayAccess
) -> None:
    """The browser uses real BFF, Gateway, PostgreSQL and Kubernetes mutation paths."""
    identity = await gateway_access.policy_controller.create_identity("browser-identity", "Browser identity change")
    assert identity.identity.uid

    async with browser_app as (app, ingress):
        page = review_view.page
        await app.login(page)
        await page.goto(f"{ingress.url}/#/sandboxes/{sandbox.name}?tab=status")
        panel = page.get_by_role("region", name="Environment identity")
        initial_identity = f"{sandbox.name}-identity"
        # Navigation finishes before the live inventory and exact environment watch populate the panel.
        await panel.get_by_role("link", name=initial_identity).wait_for(state="visible")
        await expect(panel.get_by_text(f"Credential at last check: {initial_identity}", exact=True)).to_be_visible()
        await expect(panel.get_by_role("button", name="Change identity")).to_have_count(0)

        async def change() -> dict[str, object]:
            return cast(
                dict[str, object],
                await page.evaluate(
                    """async ({path, uid, identityUid}) => {
                  const response = await fetch(path, {
                    method: 'POST', headers: {
                      'Content-Type': 'application/json', 'Connect-Protocol-Version': '1'
                    },
                    body: JSON.stringify({environmentUid: uid, actingIdentityUid: identityUid})
                  });
                  return {status: response.status, body: await response.json()};
                }""",
                    {
                        "path": procedure("environments", "SetEnvironmentIdentity"),
                        "uid": sandbox.uid,
                        "identityUid": identity.identity.uid,
                    },
                ),
            )

        refused = await change()
        assert refused["status"] == 400
        assert cast(dict[str, object], refused["body"])["code"] == "failed_precondition"
        assert (await sandbox.sandbox())["spec"]["identity"] == {"name": initial_identity}

        await sandbox.patch_sandbox_status({"stopStage": "Stopped"})
        selector = panel.get_by_role("combobox", name="Identity for next start")
        await expect(selector).to_be_visible()
        await selector.click()
        await page.get_by_role("option", name="browser-identity").click()
        await expect(panel.get_by_text("The next identity can read anything earlier agents left")).to_be_visible()
        async with page.expect_request(
            lambda request: request.method == "POST" and request.url.endswith("/SetEnvironmentIdentity")
        ) as patch:
            await panel.get_by_role("button", name="Change identity").click()
        payload = environment_service_pb2.SetEnvironmentIdentityRequest.FromString(
            (await patch.value).post_data_buffer or b""
        )
        assert payload == environment_service_pb2.SetEnvironmentIdentityRequest(
            environment_uid=sandbox.uid, acting_identity_uid=identity.identity.uid
        )
        await expect(panel.get_by_text("Current: browser-identity")).to_be_visible()
        binding = (await sandbox.sandbox())["spec"]["identity"]
        assert binding["name"] == "browser-identity"
        assert isinstance(binding["claimID"], str)
        assert binding["claimID"]


if __name__ == "__main__":
    pytest_bazel.main()
