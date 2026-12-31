"""Real-browser coverage of Session behavior through the built SPA and app service."""

import re

import grpc
import pytest_bazel
from kubernetes_asyncio import client as k8s_client
from playwright.async_api import Page, Response, expect

from agentplane.app.testing.session_browser import BrowserApp
from agentplane.controlplane.environments.api import environment_service_pb2, environment_service_pb2_grpc
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess
from agentplane.net.peertls.config import APP_URI


async def test_retained_volume_lifecycle_over_binary_connect(
    browser_app: BrowserApp, page: Page, environment: EnvironmentCluster, gateway_service: DispatcherProcess
) -> None:
    peer = gateway_service.environment_service
    async with grpc.aio.secure_channel(peer.target, peer.channel_credentials(APP_URI)) as channel:
        await environment_service_pb2_grpc.EnvironmentServiceStub(channel).CreateStoragePool(
            environment_service_pb2.CreateStoragePoolRequest(
                name="builds",
                idempotency_key="retained-volume-test",
                spec=environment_service_pb2.StoragePoolSpec(
                    kubernetes=environment_service_pb2.KubernetesStoragePool(storage_class="test-storage")
                ),
            )
        )
    # A Volume belongs to an Identity, so the launch form creates one only for an existing Identity.
    await gateway_service.policy_controller.create_identity("test-volume-owner", "Owns the retained test volume")
    prefix = "**/upstream/environments/agentplane.environments.v1.EnvironmentService/"

    def check_binary(response: Response, content_type: str = "application/proto") -> None:
        assert response.ok, response.status
        assert response.request.method == "POST"
        assert response.request.headers["content-type"] == content_type
        assert response.headers["content-type"] == content_type

    async with browser_app as (app, ingress):
        await app.login(page)
        async with page.expect_response(prefix + "WatchVolumes") as watching:
            await page.goto(f"{ingress.url}/#/environments")
        check_binary(await watching.value, "application/connect+proto")
        # The launch form starts with its Volumes section, which holds Create volume, collapsed.
        await page.get_by_role("combobox", name="Identity name", exact=True).fill("test-volume-owner")
        await page.get_by_role("option", name="test-volume-owner", exact=True).click()
        form = page.get_by_role("group", name="Environment", exact=True)
        await form.get_by_role("button", name=re.compile(r"^Volumes")).click()
        allocation = page.locator("details").filter(has=page.locator('summary:text-is("Create volume")'))
        await allocation.locator("summary").click()
        await allocation.get_by_role("combobox", name="Storage pool", exact=True).click()
        await page.get_by_role("option", name="builds", exact=True).click()
        async with page.expect_response(prefix + "CreateVolume") as creating:
            await allocation.locator("button").filter(has_text="Create volume").click()
        check_binary(await creating.value)

        await page.goto(f"{ingress.url}/#/volumes")
        pools = page.get_by_role("table", name="Storage pools")
        await expect(pools.get_by_role("row").filter(has_text="builds")).to_contain_text("10.0 GiB")
        row = page.get_by_role("table", name="Retained volumes").get_by_role("row").filter(has_text="test-storage")
        await expect(row).to_contain_text("builds")
        await row.get_by_role("button", name="Delete volume").click()
        async with page.expect_response(prefix + "DeleteVolume") as deleting:
            await page.get_by_role("dialog").get_by_role("button", name="Delete volume", exact=True).click()
        # The test API server adds PVC protection but runs no controller to release an unused claim.
        result = await deleting.value
        assert result.status == 503
        assert (await result.json())["code"] == "unavailable"
        retry = row.get_by_role("button", name="Retry deleting volume")
        await expect(retry).to_be_visible()
        core = k8s_client.CoreV1Api(environment.server.api)
        claims = await core.list_namespaced_persistent_volume_claim(environment.namespace)
        (claim,) = [item for item in claims.items if item.spec.storage_class_name == "test-storage"]
        assert claim.metadata.deletion_timestamp is not None
        assert claim.spec.storage_class_name == "test-storage"
        claim.metadata.finalizers.remove("kubernetes.io/pvc-protection")
        await core.replace_namespaced_persistent_volume_claim(claim.metadata.name, environment.namespace, claim)

        await retry.click()
        async with page.expect_response(prefix + "DeleteVolume") as retrying:
            await page.get_by_role("dialog").get_by_role("button", name="Delete volume", exact=True).click()
        check_binary(await retrying.value)
        await expect(row).to_have_count(0)
        await expect(pools.get_by_role("row").filter(has_text="builds")).to_contain_text("0 B")


if __name__ == "__main__":
    pytest_bazel.main()
