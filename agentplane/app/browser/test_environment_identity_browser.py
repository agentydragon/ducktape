"""Environment identity changes through Chromium, the Gateway and EnvironmentService's stopped-state rule."""

from typing import cast

import pytest_bazel
from playwright.async_api import expect

from agentplane.app.testing.connect import procedure
from agentplane.app.testing.replication_process import GatewayAccess
from agentplane.app.testing.session_browser import BrowserApp
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.environments.testing.controller_site import ControllerSite, reconciled_site
from testing.frontend_visual.capture import VisualPage

__all__ = ["reconciled_site"]


async def test_environment_identity_change_obeys_real_gateway_and_the_stopped_state_rule(
    review_view: VisualPage, browser_app: BrowserApp, environment: ControllerSite, gateway_access: GatewayAccess
) -> None:
    """The browser uses real BFF, Gateway, PostgreSQL and Kubernetes mutation paths."""
    identity = await gateway_access.policy_controller.create_identity("browser-identity", "Browser identity change")
    assert identity.identity.uid

    initial = await gateway_access.policy_controller.create_identity("runner-identity", "Initial identity")
    target = await environment.service.CreateEnvironment(
        environment_service_pb2.CreateEnvironmentRequest(
            name="runner", spec=await environment.pod_spec(), acting_identity_uid=initial.identity.uid
        ),
        timeout=15,
    )
    await environment.run_pod(target)
    query = environment_service_pb2.GetEnvironmentRequest(environment_uid=target.uid)
    async with browser_app as (app, ingress):
        page = review_view.page
        await app.login(page)
        await page.goto(f"{ingress.url}/#/environments/{target.name}?tab=status")
        panel = page.get_by_role("region", name="Environment identity")
        initial_identity = f"{target.name}-identity"
        # Navigation finishes before the live inventory and exact environment watch populate the panel.
        await panel.get_by_role("link", name=initial_identity).wait_for(state="visible")
        await expect(panel.get_by_text(f"Credential at last check: {initial_identity}", exact=True)).to_be_visible()
        await expect(panel.get_by_role("button", name="Change identity")).to_have_count(0)

        async def request(method: str, **fields: str) -> dict[str, object]:
            return cast(
                dict[str, object],
                await page.evaluate(
                    """async ({path, uid, fields}) => {
                  const response = await fetch(path, {
                    method: 'POST', headers: {
                      'Content-Type': 'application/json', 'Connect-Protocol-Version': '1'
                    },
                    body: JSON.stringify({environmentUid: uid, ...fields})
                  });
                  return {status: response.status, body: await response.json()};
                }""",
                    {"path": procedure("environments", method), "uid": target.uid, "fields": fields},
                ),
            )

        refused = await request("SetEnvironmentIdentity", actingIdentityUid=identity.identity.uid)
        assert refused["status"] == 400
        assert cast(dict[str, object], refused["body"])["code"] == "failed_precondition"
        assert (
            await environment.service.GetEnvironment(query, timeout=5)
        ).environment.identity_uid == initial.identity.uid

        suspended = await request("SuspendEnvironment")
        assert suspended["status"] == 200, suspended
        await environment.wait_suspended(target.uid)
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
            environment_uid=target.uid, acting_identity_uid=identity.identity.uid
        )
        await expect(panel.get_by_text("Current: browser-identity")).to_be_visible()
        current = (await environment.service.GetEnvironment(query, timeout=5)).environment
        assert current.identity_name == identity.identity.name
        assert current.identity_uid == identity.identity.uid


if __name__ == "__main__":
    pytest_bazel.main()
