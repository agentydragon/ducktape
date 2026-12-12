"""Environment identity changes through Chromium, the Gateway and EnvironmentService's stopped-state rule."""

from typing import cast

import pytest_bazel
from playwright.async_api import expect

from agentplane.app.testing.browser_certificate import BrowserCertificate
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.http2_proxy import http2_proxy
from agentplane.app.testing.replication_process import GatewayAccess, SandboxesAccess, app_process
from agentplane.history_service.testing.electric_service import ElectricService
from agentplane.sandboxes.testing.kubernetes import SandboxCluster
from testing.frontend_visual.capture import VisualPage


async def test_environment_identity_change_obeys_real_gateway_and_the_stopped_state_rule(
    review_view: VisualPage,
    db_url: str,
    event_logs: SessionHistory,
    electric: ElectricService,
    certificate: BrowserCertificate,
    sandbox: SandboxCluster,
    gateway_access: GatewayAccess,
) -> None:
    """The browser uses real BFF, Gateway, PostgreSQL and Kubernetes mutation paths."""
    identity = await gateway_access.policy_controller.create_identity("browser-identity", "Browser identity change")
    assert identity.identity.uid

    async with (
        app_process(
            db_url,
            history=event_logs.history.service,
            sandboxes=SandboxesAccess(kubeconfig=sandbox.server.kubeconfig, namespace=sandbox.namespace),
            gateway=gateway_access,
            browser_login=True,
            certificate=certificate,
            electric_url=electric.url,
        ) as app,
        http2_proxy(app.url, certificate) as ingress,
    ):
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
                    """async ({namespace, name, uid, identityUid}) => {
                  const response = await fetch(`/upstream/environments/v1/environments/${namespace}/${name}:identity`, {
                    method: 'PATCH', headers: {'Content-Type': 'application/json'},
                    body: JSON.stringify({target: {namespace, name, uid}, identityName: 'browser-identity', identityUid})
                  });
                  return {status: response.status, body: await response.json()};
                }""",
                    {
                        "namespace": sandbox.namespace,
                        "name": sandbox.name,
                        "uid": sandbox.uid,
                        "identityUid": identity.identity.uid,
                    },
                ),
            )

        refused = await change()
        assert refused["status"] == 400
        assert cast(dict[str, object], refused["body"])["code"] == 9  # FAILED_PRECONDITION
        assert (await sandbox.sandbox())["spec"]["identity"] == {"name": initial_identity}

        await sandbox.patch_sandbox_status({"stopStage": "Stopped"})
        selector = panel.get_by_role("combobox", name="Identity for next start")
        await expect(selector).to_be_visible()
        await selector.click()
        await page.get_by_role("option", name="browser-identity").click()
        await expect(panel.get_by_text("The next identity can read anything earlier agents left")).to_be_visible()
        async with page.expect_request(
            lambda request: request.method == "PATCH" and request.url.endswith(":identity")
        ) as patch:
            await panel.get_by_role("button", name="Change identity").click()
        payload = (await patch.value).post_data_json
        assert isinstance(payload, dict)
        assert payload["identityUid"] == identity.identity.uid
        await expect(panel.get_by_text("Current: browser-identity")).to_be_visible()
        assert (await sandbox.sandbox())["spec"]["identity"] == {"name": "browser-identity"}


if __name__ == "__main__":
    pytest_bazel.main()
