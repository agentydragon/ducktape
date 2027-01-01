import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { appMount, visual, mobile } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./volumes.fixture";

vi.setConfig({ testTimeout: 60000 });

const mount = appMount((route) => window.volumes.mountRoute(route));

/** A collapsible launch section's toggle, named by its title followed by its summary. */
function section(page: Page, title: "Pod resources" | "Volumes") {
  return page
    .getByRole("group", { name: "Environment", exact: true })
    .getByRole("button", { name: new RegExp(`^${title}`) });
}

async function open(page: Page, title: "Pod resources" | "Volumes") {
  await section(page, title).click();
  await expect(section(page, title)).toHaveAttribute("aria-expanded", "true");
}

visual("test_volumes_picker", "both", async (page, capture) => {
  await mount(page, "/environments");
  // A launch reuses or creates only Volumes of an existing Identity.
  await page.getByRole("combobox", { name: "Identity name", exact: true }).fill("referenced");
  await page.getByRole("option", { name: "referenced-identity", exact: true }).click();
  await open(page, "Volumes");
  await page
    .getByRole("radiogroup", { name: "Workspace volume source" })
    .getByText("Use existing", { exact: true })
    .click();
  const picker = page.getByRole("table", { name: "Available volumes" });
  await expect(picker).toBeVisible();
  await expect(picker.getByRole("button", { name: "Delete" })).toHaveCount(0);
  await capture({ target: page.locator("#app") });
  const allocation = page.locator("details").filter({ has: page.locator('summary:text-is("Create volume")') });
  await allocation.locator("summary").click();
  await allocation.getByRole("combobox", { name: "Storage pool", exact: true }).click();
  await page.getByRole("option", { name: "builds", exact: true }).click();
  await capture({ target: allocation, checkpoint: "pool-allocation" });
  await allocation.getByLabel("Capacity (GiB)", { exact: true }).fill("42");
  await allocation.locator("button").filter({ hasText: "Create volume" }).click();
  await expect(picker.getByRole("row").filter({ hasText: "test-storage" })).toBeVisible();
});

visual("test_volumes_inventory_last_seen", mobile, async (page, capture) => {
  await page.evaluate(() => window.volumes.volumeFlags.set("volumeStreamDropped"));
  await page.evaluate(() => window.volumes.ageOutage(10000));
  await mount(page, "/volumes");
  const table = page.getByRole("table", { name: "Retained volumes" });
  await expect(table.getByRole("link", { name: "ready-environment" })).toBeVisible();
  await expect(page.getByText("Last seen 10 s ago")).toBeVisible();
  const uid = "98f6fba0-f271-4533-a721-b15667023ab1";
  await expect(table.getByRole("button", { name: `Delete volume ${uid}`, exact: true })).toBeDisabled();
  await capture({ target: page.locator("#app") });
});

async function expandBuildsPool(page: Page) {
  await mount(page, "/volumes");
  const pools = page.getByRole("table", { name: "Storage pools" });
  const builds = pools.getByRole("button", { name: "builds", exact: true });
  await builds.click();
  await expect(pools.getByText("test-pool-uid", { exact: true })).toBeVisible();
  return { pools, builds, refresh: page.getByRole("button", { name: "Refresh pools", exact: true }) };
}

visual("test_storage_pool_refresh_keeps_rows", "both", async (page, capture) => {
  const { pools, builds, refresh } = await expandBuildsPool(page);
  const retained = await builds.elementHandle();
  await page.evaluate(() => window.volumes.delayNextPoolRead());
  await refresh.click();
  await expect(refresh).toBeDisabled();
  await expect(pools).toContainText("100.0 GiB");
  await expect(builds).toHaveAttribute("aria-expanded", "true");
  await page.evaluate(() => window.volumes.finishDelayedPoolRead(123n << 30n));
  await expect(pools).toContainText("123.0 GiB");
  await expect(builds).toHaveAttribute("aria-expanded", "true");
  expect(await retained!.evaluate((element) => element.isConnected)).toBe(true);
  await capture({ target: pools, checkpoint: "new-totals" });

  await page.evaluate(() => window.volumes.failNextPoolRead());
  await refresh.click();
  await expect(page.getByRole("alert")).toContainText("Could not list storage pools");
  await expect(pools).toHaveCount(0);
});

visual("test_storage_pool_refresh_waiting", "both", async (page, capture) => {
  const { pools, refresh } = await expandBuildsPool(page);
  await page.evaluate(() => window.volumes.delayNextPoolRead({ forScreenshot: true }));
  await refresh.click();
  await expect(refresh).toBeDisabled();
  await expect(pools).toContainText("100.0 GiB");
  await capture({ target: page.locator("#app"), checkpoint: "refresh-pending" });
});

visual("test_volumes_inventory", "both", async (page, capture) => {
  await mount(page, "/volumes");
  const pools = page.getByRole("table", { name: "Storage pools" });
  const builds = pools.getByRole("row").filter({ hasText: "builds" });
  await expect(builds).toContainText("Kubernetes · hdd");
  await expect(builds).toContainText("100.0 GiB");
  await expect(builds).toContainText("200.0 GiB");
  await expect(
    pools.getByRole("row").filter({ hasText: "fast" }).getByRole("img", { name: "Unlimited" })
  ).toBeVisible();
  const table = page.getByRole("table", { name: "Retained volumes" });
  const row = (id: string) =>
    table.getByRole("row").filter({ has: page.getByRole("button", { name: id, exact: true }) });
  await expect(row("98f6fba0")).toContainText("builds");
  await expect(row("0a5e7c31").getByRole("img", { name: /cannot use it/ })).toBeVisible();
  await expect(table.getByRole("link", { name: "ready-environment" })).toHaveAttribute(
    "href",
    "#/environments/ready-environment"
  );
  const uid = "98f6fba0-f271-4533-a721-b15667023ab1";
  const deleteVolume = table.getByRole("button", { name: `Delete volume ${uid}`, exact: true });
  await expect(deleteVolume).toBeVisible();
  // Every row has a delete button; those it refuses are disabled and say why.
  await expect(table.locator('button[aria-label^="Delete volume"]:enabled')).toHaveCount(4);
  await capture({ target: page.locator("#app") });
  await page.getByRole("button", { name: "Delete unused (4)" }).click();
  const bulk = page.getByRole("dialog", { name: "Delete unused volumes?" });
  // The archived Session's store is offered, but left out until chosen.
  await expect(bulk.getByRole("checkbox", { name: "Harness stores of closed Sessions" })).not.toBeChecked();
  await expect(bulk.getByText("115.0 GiB total", { exact: false })).toBeVisible();
  await expect(bulk.getByText("7b1d9e42", { exact: false })).toHaveCount(0);
  await expect(bulk.getByText("de124a9d", { exact: false })).toHaveCount(0);
  await expect(bulk.getByRole("button", { name: "Delete 3 volumes" })).toBeEnabled();
  await capture({ target: bulk, checkpoint: "confirm_unused_volumes" });
  await bulk.getByRole("button", { name: "Cancel" }).click();
  await expect(bulk).toHaveCount(0);
  await deleteVolume.click();
  const dialog = page.getByRole("dialog", { name: "Delete retained volume?" });
  await expect(dialog.getByText(uid)).toBeVisible();
  await capture({ target: dialog, checkpoint: "confirm_volume_deletion" });
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toHaveCount(0);
  const search = page.getByRole("searchbox", { name: "Search volumes" });
  await search.fill("DirectoryTree");
  await expect(page.getByRole("button", { name: "Delete matching unused (3)" })).toBeEnabled();
  const details = table.getByRole("button", { name: "de124a9d", exact: true });
  await details.click();
  await deleteVolume.click();
  await dialog.getByRole("button", { name: "Delete volume", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  const expandedEnvironmentLinks = table.getByRole("link", { name: "ready-environment" });
  await expect(expandedEnvironmentLinks).toHaveCount(2);
  for (const link of await expandedEnvironmentLinks.all()) {
    await expect(link).toBeVisible();
    await expect(link).toHaveAttribute("href", "#/environments/ready-environment");
  }
  await expect(table.getByText(uid.slice(0, 8), { exact: true })).toHaveCount(0);
  await expect(search).toHaveValue("DirectoryTree");
  await expect(details).toHaveAttribute("aria-expanded", "true");
  await expect(builds).toContainText("0 B");
  await pools.getByRole("button", { name: "builds", exact: true }).click();
  await expect(pools.getByText("test-pool-uid", { exact: true })).toBeVisible();
  await capture({ target: page.locator("#app"), checkpoint: "after_volume_deletion" });
});

visual("test_volumes_delete_refusal", "both", async (page, capture) => {
  await mount(page, "/volumes");
  const table = page.getByRole("table", { name: "Retained volumes" });
  const store = table.getByRole("button", { name: "Delete volume de124a9d-f271-4533-a721-b15667023ab2", exact: true });
  await expect(store).toBeDisabled();
  // A tap or click lands on the explanation around the disabled button and pins it open.
  await store.locator("xpath=..").click();
  await expect(page.getByRole("tooltip")).toContainText("Attached to Environment ready-environment");
  await capture();
});

visual("test_volumes_session_link_shows_name", "both", async (page, capture) => {
  await mount(page, "/volumes");
  const table = page.getByRole("table", { name: "Retained volumes" });
  const link = table.getByRole("link", { name: "Running session" });
  await expect(link).toBeVisible();
  await expect(link).toHaveAttribute("href", "#/sessions/5f1c4a2e-0000-4000-8000-000000000002");
  await capture({ target: link.locator("xpath=ancestor::tr[1]") });
});

visual("test_environment_form_test_coder_preset_layout", "both", async (page, capture) => {
  await mount(page, "/environments?preset=test-coder");
  await expect(page.getByRole("combobox", { name: "Launch preset" })).toBeVisible();
  // Collapsed, each section summarizes the preset's values.
  await expect(section(page, "Pod resources")).toHaveAttribute("aria-expanded", "false");
  await expect(section(page, "Pod resources")).toContainText("8Gi memory");
  await expect(section(page, "Volumes")).toContainText("New 20.0 GiB workspace volume on builds");
  await expect(page.getByRole("group", { name: "Workspace volume" })).toHaveCount(0);
  await expect(
    page.getByText(
      "Fills the Pod or VM, storage, and the Identity or its policy sets. Session defaults stay in app configuration."
    )
  ).toBeVisible();
  await expect(page.locator('.mantine-Pill-root:has-text("test-pr-failed-jobs")').first()).toBeAttached();
  await expect(page.locator(".mantine-Pill-root")).toHaveCount(14);
  const environments = page
    .getByRole("table")
    .filter({ has: page.getByRole("columnheader", { name: "Name", exact: true }) });
  await expect(environments.getByRole("columnheader").first()).toHaveText("Name");
  await expect(environments.getByRole("columnheader", { name: "Status", exact: true })).toHaveCount(0);
  const rows = environments.locator("tbody tr");
  await expect(rows).toHaveCount(3);
  for (const row of await rows.all()) {
    await expect(row.locator("td").nth(0).locator(".agentplane-mark")).toHaveCount(1);
  }
  await capture({ target: page.locator("#app") });
  await open(page, "Pod resources");
  await open(page, "Volumes");
  const workspace = page.getByRole("group", { name: "Workspace volume" });
  await expect(workspace.getByRole("combobox", { name: "Storage pool" })).toHaveValue("builds");
  await expect(workspace.getByLabel("Capacity (GiB)")).toHaveValue("20");
  await expect(page.getByRole("textbox", { name: "Memory limit" })).toHaveValue("8Gi");
  await page.mouse.move(0, 0);
  await capture({ target: page.getByRole("group", { name: "Environment", exact: true }), checkpoint: "expanded" });
});

visual("test_launch_storage_recovery", "both", async (page, capture) => {
  await mount(page, "/environments?preset=test-coder");
  await open(page, "Volumes");
  const store = page.getByRole("group", { name: "Harness store" });
  await expect(store.getByRole("combobox", { name: "Storage pool" })).toHaveValue("builds");
  await expect(store.getByLabel("Capacity (bytes)")).toHaveValue("8000000000");
  await store.getByLabel("Capacity (bytes)").fill("100000000000");
  await page.getByRole("button", { name: "New environment", exact: true }).click();
  const recovery = page.getByRole("group", { name: /Launch interrupted/ });
  await expect(recovery).toContainText("Pool capacity exceeded");
  await expect(recovery).toContainText("Created · test-storage");
  await expect(recovery).toContainText("Unconfirmed");
  await capture({ target: recovery });
  await recovery.getByRole("button", { name: "Edit launch" }).click();
  await open(page, "Volumes");
  await page
    .getByRole("radiogroup", { name: "Workspace volume source" })
    .getByText("Use existing", { exact: true })
    .click();
  const picker = page.getByRole("table", { name: "Available volumes" });
  await picker
    .getByRole("row")
    .filter({ hasText: "test-storage" })
    .getByRole("button", { name: /^Select / })
    .click();
  const workspace = page.getByRole("group", { name: "Workspace volume" });
  await expect(workspace.getByRole("combobox", { name: "Storage pool" })).toHaveCount(0);
  await expect(store.getByLabel("Capacity (bytes)")).toHaveValue("100000000000");
  await capture({ target: workspace, checkpoint: "reused-workspace" });
});

visual("test_environment_form_vm", "both", async (page, capture) => {
  await mount(page, "/environments?preset=test-coder");
  await open(page, "Pod resources");
  const memory = page.getByRole("textbox", { name: "Memory limit" });
  await expect(memory).toHaveValue("8Gi");
  await page.getByText("VM", { exact: true }).click();
  await expect(memory).toHaveCount(0);
  await capture({ target: page.getByRole("group", { name: "Environment", exact: true }) });
});
