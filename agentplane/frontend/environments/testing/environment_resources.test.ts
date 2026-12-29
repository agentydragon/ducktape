import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { visual, desktop, mobile } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./environment_resources_controls";

declare global {
  interface Window {
    resourcesControls: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.resourcesControls.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}
async function openRawSwitches(page: Page) {
  const switches = page.locator("label").filter({ hasText: /^Raw$/ });
  await expect(switches.first()).toBeVisible();
  for (const control of await switches.all()) await control.click();
  await expect(page.locator('input[type="checkbox"]:checked').first()).toBeAttached();
}
visual("test_environment_status_raw_switches", "both", async (page, capture) => {
  await mount(page, "/environments/ready-environment?tab=status");
  await expect(page.getByRole("rowheader", { name: "ServiceAccount", exact: true })).toHaveCount(0);
  await openRawSwitches(page);
  await expect(page.locator(".ui-code-block").first()).toBeVisible();
  await capture({ target: page.locator("#app") });
});

for (const [id, size] of [
  ["desktop", desktop],
  ["landscape", { ...desktop, width: 740, height: 360 }],
] as const) {
  visual("test_running_environment_status_hover" + "[" + id + "]", size, async (page, capture) => {
    await page.evaluate(() => window.resourcesControls.setRunningEnvironmentConditions("ready-environment"));
    await mount(page, "/environments/ready-environment");
    const status = page.locator(".agentplane-topbar-title").getByRole("button", { name: "Environment status: Ready" });
    await expect(status.getByRole("img", { name: "Low memory", exact: true })).toBeVisible();
    await expect(status.getByRole("img", { name: "Low disk space", exact: true })).toBeVisible();
    await capture({
      target: page.locator(".agentplane-topbar-title"),
      checkpoint: "environment-header-resource-warnings",
    });
    await status.hover();
    const preview = page.getByRole("dialog", { name: "Environment status" });
    const usage = preview.getByRole("table", { name: "Resource usage" });
    for (const [resource, warning, used] of [
      ["codex-executor", "Low memory", "90.3%"],
      ["Workspace backing filesystem", "Low disk space", "93.2%"],
    ] as const) {
      const row = usage.getByRole("row").filter({ hasText: resource });
      await expect(row.getByRole("img", { name: warning, exact: true })).toBeVisible();
      await expect(row.getByRole("cell", { name: used, exact: true })).toBeVisible();
    }
    await expect(preview.getByRole("link", { name: "Open Status" })).toHaveCount(0);
    await expect(preview).toContainText("3 of 3 containers running");
    await expect(preview).not.toContainText("EnvironmentRuntimeConnected");
    await expect(preview).toBeInViewport({ ratio: 1 });
    await capture({ target: status, include: preview });
    await status.focus();
    await page.keyboard.press("Enter");
    await preview.getByRole("link", { name: "Open Status" }).press("Enter");
    await expect(page.getByRole("tab", { name: "Status", exact: true })).toHaveAttribute("aria-selected", "true");
    await expect(preview).toBeHidden();
  });
}

visual("test_environment_status_last_seen", mobile, async (page, capture) => {
  await page.evaluate(() => window.resourcesControls.setFlag("watchStale"));
  await page.evaluate(() => window.resourcesControls.ageOutage(90000));
  await mount(page, "/environments/ready-environment?tab=status");
  await expect(page.getByText("Last seen", { exact: false }).first()).toBeVisible();
  await expect(page.getByText("Credential at last check: environment-policy-identity")).toBeVisible();
  await expect(page.getByLabel("Wake on message for ready-environment")).toBeDisabled();
  await capture({ target: page.locator("#app") });
});

for (const kind of ["vm", "pod"]) {
  visual("test_environment_resources" + "[" + kind + "]", "both", async (page, capture) => {
    if (kind === "vm") {
      await page.evaluate(() => window.resourcesControls.asVmEnvironment("ready-environment"));
    }
    await mount(page, "/environments/ready-environment?tab=status");
    const resources = page.getByRole("heading", { name: "Resources", exact: true }).locator("../..");
    if (kind === "pod") {
      for (const container of ["environment-runtime", "codex-executor", "egress-sidecar"]) {
        await expect(resources.getByRole("progressbar", { name: `${container} used` })).toBeVisible();
      }
      await expect(resources.getByRole("progressbar", { name: "Workspace backing filesystem used" })).toBeVisible();
    } else {
      await expect(resources.getByRole("progressbar", { name: "Guest RAM used" })).toBeVisible();
      await expect(resources.getByRole("progressbar", { name: "Guest workspace used" })).toBeVisible();
      await expect(resources.getByText("Workspace backing filesystem")).toHaveCount(0);
    }
    await expect(resources.getByText("Low memory", { exact: false })).toBeVisible();
    await capture({ target: resources });
  });
}

visual("test_environment_status", "both", async (page, capture) => {
  await mount(page, "/environments/ready-environment?tab=status");
  const diagnostics = page.getByTestId("environment-environment-runtime-diagnostics");
  await page.getByText("PID 18001", { exact: true }).waitFor({ state: "visible" });
  await diagnostics.getByText("Blocked at History acknowledgement", { exact: false }).waitFor({ state: "visible" });
  await page.getByText("Acknowledged cursor · 18 of 19 · sealed yes", { exact: true }).waitFor({ state: "visible" });
  const assignment = diagnostics.getByText("Assigned Sessions · ready-session", { exact: true });
  await assignment.waitFor({ state: "visible" });
  await expect(page.getByRole("progressbar", { name: "Workspace backing filesystem used" })).toBeVisible();
  await capture({ checkpoint: "status-overview" });
  await diagnostics.evaluate((element) => element.scrollIntoView({ block: "start", inline: "nearest" }));
  await expect(assignment).toBeInViewport();
  await capture({ target: diagnostics });
});

visual("test_vm_console_to_sessions_tab", desktop, async (page, capture) => {
  await page.evaluate(() => window.resourcesControls.asVmEnvironment("ready-environment"));
  await mount(page, "/environments/ready-environment?tab=console");
  await expect(page.getByRole("tab", { name: "Console" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByLabel("Console output")).toBeVisible();
  await expect(page.getByLabel("Console output")).toContainText("guest console output");
  await capture({ target: page.locator("#app"), checkpoint: "vm-console-before-sessions" });
  await page.getByRole("tab", { name: "Sessions" }).click();
  await expect(page.getByRole("tab", { name: "Sessions" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("button", { name: "New session", exact: true })).toBeVisible();
  await capture({ target: page.locator("#app"), checkpoint: "vm-console-to-sessions" });
});

visual("test_pod_environment_hides_vm_console", "both", async (page, capture) => {
  await mount(page, "/environments/ready-environment?tab=console");
  await expect(
    page.locator(".agentplane-topbar-title").getByRole("button", { name: "Environment status: Ready" })
  ).toBeVisible();
  await expect(page.getByRole("tab", { name: "Sessions" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("tab", { name: "Console" })).toHaveCount(0);
  await expect(page.getByLabel("Console output")).toHaveCount(0);
  await capture({ target: page.getByRole("tablist") });
});
