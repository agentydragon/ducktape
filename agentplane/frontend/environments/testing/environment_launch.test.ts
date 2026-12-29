import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import { visual, desktop, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./environment_launch_controls";

declare global {
  interface Window {
    launch: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.launch.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}
async function inViewport(target: Locator) {
  await expect(target).toBeVisible();
  await expect(target).toBeInViewport({ ratio: 1 });
}
async function focus(page: Page, target: Locator) {
  await target.evaluate((el) => el.scrollIntoView({ block: "center", inline: "nearest" }));
  await waitForStable(page);
  await inViewport(target);
}
for (const [id, environment, pending, reason] of [
  ["suspended", "suspended-environment", false, "Resume it or enable wake on send"],
  ["not-ready", "pending-environment", false, "Waiting for the environment-runtime image"],
  ["unconfirmed-create", "ready-environment", true, "Check its status"],
] as const) {
  visual("test_create_session_disabled_tooltip" + "[" + id + "]", "both", async (page, capture) => {
    if (pending) {
      await page.evaluate(
        (name) => sessionStorage.setItem(`agentplane:pending-create:${name}`, "unconfirmed-session"),
        environment
      );
    }
    await mount(page, `/environments/${environment}`);
    await page.getByRole("button", { name: "New session", exact: true }).click();
    await expect(page.getByRole("combobox", { name: "Model" })).not.toHaveValue("");
    const button = page.getByRole("button", { name: "Create session", exact: true });
    await expect(button).toBeDisabled();
    if (pending) {
      await expect(
        page.getByRole("button", { name: "Forget attempt; Session creation may still complete" })
      ).toBeVisible();
    }
    const inlineReason = page
      .getByRole("group", { name: "New session" })
      .getByRole("status")
      .filter({ hasText: reason });
    if (page.viewportSize()!.width < 768) {
      await expect(inlineReason).toBeVisible();
      await button.scrollIntoViewIfNeeded();
      await expect(inlineReason).toBeInViewport({ ratio: 1 });
      await capture({ target: button, include: inlineReason });
      return;
    }
    const wrapper = button.locator("..");
    await wrapper.hover();
    const tooltip = page.getByRole("tooltip");
    await expect(tooltip).toContainText(reason);
    await expect(tooltip).toBeInViewport({ ratio: 1 });
    await capture({ target: button, include: tooltip });
    await page.mouse.move(0, 0);
    await expect(tooltip).toBeHidden();
    await page.getByRole("button", { name: "Close", exact: true }).focus();
    await page.keyboard.press("Tab");
    await expect(wrapper).toBeFocused();
    await expect(tooltip).toBeVisible();
    await expect(tooltip).toContainText(reason);
  });
}

visual("test_environment_create_session_suspended", "both", async (page, capture) => {
  await page.evaluate(() => window.launch.addSuspendedEnvironments());
  await mount(page, "/environments/idle-suspended-environment");
  await expect(page.getByText("Creating a session will wake the Environment.", { exact: false })).toBeVisible();
  await page.getByRole("button", { name: "New session", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Model" })).not.toHaveValue("");
  await expect(page.getByRole("button", { name: "Create session" })).toBeEnabled();
  await capture({ target: page.locator("#app") });
});

visual("test_environment", "both", async (page, capture) => {
  await mount(page, "/environments/ready-environment");
  await expect(page.getByRole("table")).toBeVisible();
  await capture({ target: page.locator("#app") });
  await page.getByRole("button", { name: "More Environment actions" }).click();
  await expect(page.getByRole("menuitem", { name: "Environment traces Grafana" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Identity LLM traces Langfuse" })).toBeVisible();
  for (const brandItem of ["Environment traces Grafana", "Identity LLM traces Langfuse"]) {
    const icon = page.getByRole("menuitem", { name: brandItem }).locator("img");
    await icon.evaluate((img: HTMLImageElement) => img.decode());
  }
  await capture({ checkpoint: "environment_trace_menu" });
  await page.getByRole("button", { name: "More Environment actions" }).click();
  const IDLE_SESSION = await page.evaluate(() => window.launch.IDLE_SESSION);
  await page.getByRole("button", { name: `More actions for ${IDLE_SESSION}` }).click();
  await expect(page.getByRole("menuitem", { name: "Session traces Grafana" })).toBeVisible();
  await capture({ checkpoint: "session_trace_menu" });
  await page.getByRole("button", { name: "New session", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Model" })).not.toHaveValue("");
  await expect(page.getByRole("button", { name: "Create session" })).toBeEnabled();
  await capture({ target: page.locator("#app"), checkpoint: "new_session" });
  for (const [label, checkpoint] of [
    ["Standing instructions", "standing_instructions"],
    ["Session setup script", "session_setup_script"],
  ] as const) {
    const toggle = page.getByRole("button", { name: label, exact: true });
    await expect(toggle).toBeVisible();
    await toggle.click();
    const textarea = page.getByRole("textbox", { name: label });
    await expect(textarea).toBeVisible();
    await focus(page, textarea);
    await page.mouse.move(0, 0);
    await capture({ target: page.locator("#app"), checkpoint: `${checkpoint}_expanded` });
  }
});

visual("test_central_sampler_launch", "both", async (page, capture) => {
  await page.evaluate(() => window.launch.setFlag("centralSamplerEnabled"));
  await mount(page, "/environments/ready-environment");
  await page.getByRole("button", { name: "New session", exact: true }).click();
  await page.getByRole("combobox", { name: "Harness", exact: true }).click();
  await page.getByRole("option", { name: "Central sampler" }).click();
  await expect(page.getByRole("combobox", { name: "Model" })).not.toHaveValue("");
  await expect(page.getByRole("button", { name: "Create session" })).toBeEnabled();
  await page.getByRole("button", { name: "Session setup script", exact: true }).click();
  const script = page.getByRole("textbox", { name: "Session setup script" });
  await expect(script).toBeVisible();
  await script.fill("printf 'workspace ready\\n' > setup-marker.txt");
  await focus(page, script);
  await page.mouse.move(0, 0);
  await capture({ target: page.locator("#app") });
});

visual("test_waiting_session_follows_live_projection_and_survives_return", desktop, async (page, capture) => {
  await page.evaluate(() => window.launch.queueCreateResponse());
  await mount(page, "/environments/ready-environment?tab=sessions");
  await page.getByRole("button", { name: "New session", exact: true }).click();
  await page.getByRole("button", { name: "Create session" }).click();
  const pending = page.getByRole("status").filter({ hasText: "Session creation" });
  await expect(pending).toContainText("Waiting for the placement owner");
  const match = /Session ([0-9a-f-]{36})/.exec(await pending.innerText());
  if (!match) throw new Error("Missing queued session ID");
  await page.evaluate(() => window.launch.projectQueuedSession());
  await expect(page).toHaveURL(new RegExp(match[1]!));
  const sidebar = page.locator(".agentplane-sidebar-list-row-name").filter({ hasText: "Waiting Session" });
  await expect(sidebar).toBeVisible();
  await page.locator("a.agentplane-sidebar-list-group-link").filter({ hasText: "ready-environment" }).click();
  await page.getByRole("tab", { name: "Sessions" }).click();
  await expect(page.getByRole("row", { name: /Waiting Session/ })).toBeVisible();
  await expect(sidebar).toBeVisible();
  await capture({ target: page.locator("#app") });
});
