"""Real-browser coverage of Session behavior through the built SPA and app service."""

import grpc
import pytest_bazel
from kubernetes_asyncio import client as k8s_client
from playwright.async_api import Page, Response, expect

from agentplane.app.browser.session_browser_helpers import route_once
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
        await expect(page.get_by_text("No retained volumes.", exact=True)).to_be_visible()
        await expect(pools.get_by_role("row").filter(has_text="builds")).to_contain_text("0 B")


async def test_storage_settings_preserve_saved_session_totals_on_upgrade(browser_app: BrowserApp, page: Page) -> None:
    async with browser_app as (app, ingress):
        await app.login(page)
        url = f"{ingress.url}/seed-cache"
        await route_once(page, url, lambda route: route.fulfill(content_type="text/html", body="<html></html>"))
        await page.goto(url)
        await page.evaluate(
            """async () => {
                const bucket = await navigator.storageBuckets.open("agentplane-history");
                await new Promise((resolve, reject) => {
                    const request = bucket.indexedDB.open("agentplane-history-v2", 1);
                    request.onupgradeneeded = () => {
                        const db = request.result;
                        db.createObjectStore("entries", {keyPath: "id"});
                        db.createObjectStore("usage", {keyPath: "id"}).createIndex("eviction", "used");
                        db.createObjectStore("totals").put({threads: 2, bytes: 1536}, "history");
                    };
                    request.onerror = () => reject(request.error);
                    request.onsuccess = () => { request.result.close(); resolve(); };
                });
            }"""
        )
        await page.goto(f"{ingress.url}/#/environments")
        await page.get_by_role("button", name="Settings", exact=True).click()
        await page.get_by_role("tab", name="Storage", exact=True).click()
        storage = page.get_by_role("tabpanel", name="Storage", exact=True)
        await expect(storage.get_by_text("2 sessions", exact=True)).to_be_visible()
        await expect(storage.get_by_text("1.5 KiB of saved history", exact=True)).to_be_visible()


if __name__ == "__main__":
    pytest_bazel.main()
