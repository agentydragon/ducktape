import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { visual, mobile } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./volumes_controls";

declare global {
  interface Window {
    volumes: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.volumes.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}

visual("test_volumes_picker", "both", async (page, capture) => {
  await mount(page, "/environments");
  await page.getByRole("button", { name: "Choose Workspace volume" }).click();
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
  await expect(picker.getByText("test-storage", { exact: true })).toBeVisible();
});

visual("test_volumes_inventory_last_seen", mobile, async (page, capture) => {
  await page.evaluate(() => window.volumes.setFlag("volumeStreamDropped"));
  await page.evaluate(() => window.volumes.ageOutage(10000));
  await mount(page, "/volumes");
  const table = page.getByRole("table", { name: "Retained volumes" });
  await expect(table.getByRole("link", { name: "ready-environment" })).toBeVisible();
  await expect(page.getByText("Last seen 10 s ago")).toBeVisible();
  const uid = "98f6fba0-f271-4533-a721-b15667023ab1";
  await expect(table.getByRole("button", { name: `Delete volume ${uid}`, exact: true })).toBeDisabled();
  await capture({ target: page.locator("#app") });
});

visual("test_volumes_inventory", "both", async (page, capture) => {
  await mount(page, "/volumes");
  const pools = page.getByRole("table", { name: "Storage pools" });
  const builds = pools.getByRole("row").filter({ hasText: "builds" });
  await expect(builds).toContainText("Kubernetes · hdd");
  await expect(builds).toContainText("100.0 GiB");
  await expect(builds).toContainText("200.0 GiB");
  await expect(pools.getByRole("row").filter({ hasText: "fast" })).toContainText("Unlimited");
  await expect(page.getByText("Available", { exact: true })).toHaveCount(2);
  const table = page.getByRole("table", { name: "Retained volumes" });
  await expect(table.getByText("builds", { exact: true })).toBeVisible();
  await expect(table.getByText("Unpooled", { exact: true })).toBeVisible();
  await expect(table.getByRole("link", { name: "ready-environment" })).toHaveAttribute(
    "href",
    "#/environments/ready-environment"
  );
  const uid = "98f6fba0-f271-4533-a721-b15667023ab1";
  const deleteVolume = table.getByRole("button", { name: `Delete volume ${uid}`, exact: true });
  await expect(deleteVolume).toBeVisible();
  await expect(table.getByRole("button", { name: "Delete" })).toHaveCount(2);
  await capture({ target: page.locator("#app") });
  await page.getByRole("button", { name: "Delete unused (2)" }).click();
  const bulk = page.getByRole("dialog", { name: "Delete 2 unused volumes?" });
  await expect(bulk.getByText("110.0 GiB total", { exact: false })).toBeVisible();
  await expect(bulk.getByText("de124a9d", { exact: false })).toHaveCount(0);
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
  await expect(page.getByRole("button", { name: "Delete matching unused (1)" })).toBeEnabled();
  const details = table.locator("details").filter({ hasText: "de124a9d" });
  await details.locator("summary").click();
  await deleteVolume.click();
  await dialog.getByRole("button", { name: "Delete volume", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(table.getByRole("link", { name: "ready-environment" })).toBeVisible();
  await expect(table.getByText(uid.slice(0, 8), { exact: true })).toHaveCount(0);
  await expect(search).toHaveValue("DirectoryTree");
  await expect(details).toHaveJSProperty("open", true);
  await expect(builds).toContainText("0 B");
  await builds.locator("summary").click();
  await expect(builds.getByText("Pool UID: test-pool-uid")).toBeVisible();
  await capture({ target: page.locator("#app"), checkpoint: "after_volume_deletion" });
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
  const workspace = page.getByRole("group", { name: "Workspace volume" });
  await expect(workspace.getByRole("combobox", { name: "Storage pool" })).toHaveValue("builds");
  await expect(workspace.getByLabel("Capacity (GiB)")).toHaveValue("20");
  await expect(page.getByRole("textbox", { name: "Memory limit" })).toHaveValue("8Gi");
  await expect(
    page.getByText(
      "Fills the Pod or VM, storage, policy sets, and inbox tags. Session defaults stay in app configuration."
    )
  ).toBeVisible();
  await expect(page.locator('.mantine-Pill-root:has-text("test-pr-failed-jobs")').first()).toBeAttached();
  await expect(page.locator(".mantine-Pill-root")).toHaveCount(14);
  const environments = page
    .getByRole("table")
    .filter({ has: page.getByRole("columnheader", { name: "Status", exact: true }) });
  const headers = environments.locator("thead tr th");
  await expect(headers.nth(0)).toHaveText("Status");
  await expect(headers.nth(1)).toHaveText("Name");
  const rows = environments.locator("tbody tr");
  await expect(rows).toHaveCount(3);
  for (const row of await rows.all()) {
    await expect(row.locator("td").nth(0).locator(".agentplane-mark")).toHaveCount(1);
  }
  await capture({ target: page.locator("#app") });
});

visual("test_launch_storage_recovery", "both", async (page, capture) => {
  await mount(page, "/environments?preset=test-coder");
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
  await page.getByRole("button", { name: "Choose Workspace volume" }).click();
  const picker = page.getByRole("table", { name: "Available volumes" });
  await picker.getByRole("row").filter({ hasText: "test-storage" }).getByRole("button").click();
  const workspace = page.getByRole("group", { name: "Workspace volume" });
  await expect(workspace.getByRole("combobox", { name: "Storage pool" })).toHaveCount(0);
  await expect(store.getByLabel("Capacity (bytes)")).toHaveValue("100000000000");
  await capture({ target: workspace, checkpoint: "reused-workspace" });
});

visual("test_environment_form_vm", "both", async (page, capture) => {
  await mount(page, "/environments?preset=test-coder");
  const memory = page.getByRole("textbox", { name: "Memory limit" });
  await expect(memory).toHaveValue("8Gi");
  await page.getByText("VM", { exact: true }).click();
  await expect(memory).toHaveCount(0);
  await capture({ target: page.getByRole("group", { name: "Environment", exact: true }) });
});
