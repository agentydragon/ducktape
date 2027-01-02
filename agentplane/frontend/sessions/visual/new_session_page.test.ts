import { expect } from "playwright/test";
import { vi } from "vitest";
import { appMount, desktop, mobile, visual } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./new_session_page.fixture";

vi.setConfig({ testTimeout: 60000 });
const mount = appMount((route) => window.newSessionPage.mountApp(route));

for (const [name, width, query, harness] of [
  ["sampler_with_existing_identity", desktop, "preset=test-existing", "Central sampler"],
  ["sampler_with_new_identity", desktop, "preset=test-new", "Central sampler"],
  ["codex_with_environment", desktop, "preset=test-codex&environment=", "Codex"],
  ["sampler_with_setup_and_environment", desktop, "preset=test-sampler-with-setup&environment=", "Central sampler"],
  ["opened_from_environment", desktop, "environment=", "Codex"],
  ["sampler_with_new_identity_on_phone", mobile, "preset=test-new", "Central sampler"],
] as const) {
  visual(name, width, async (page, capture) => {
    const environment = await page.evaluate(() => window.newSessionPage.seedNewSessionPresets());
    await mount(page, "/sessions/new?" + query + (query.endsWith("=") ? environment : ""));
    const form = page.getByRole("region", { name: "New session" });
    await expect(form.getByRole("combobox", { name: "Harness", exact: true })).toHaveValue(harness);
    await expect(form.getByRole("combobox", { name: "Model", exact: true })).not.toHaveValue("");
    const workspaceHint = form.getByText("Say where to work in the standing instructions.", { exact: true });
    if (query.endsWith("=")) await expect(workspaceHint).toBeHidden();
    else await expect(workspaceHint).toBeVisible();
    if (name.includes("new_identity")) {
      await expect(form.getByRole("textbox", { name: "New Identity name" })).toBeVisible();
    } else {
      await expect(form.getByRole("link", { name: "referenced-identity", exact: true })).toBeVisible();
    }
    if (name === "sampler_with_setup_and_environment") {
      await expect(form.getByRole("combobox", { name: "Environment", exact: true })).toHaveValue("ready-environment");
      await expect(form.getByRole("combobox", { name: "Existing Identity" })).toHaveCount(0);
      await expect(form.getByRole("button", { name: "Create session" })).toBeEnabled();
      await form.getByRole("button", { name: "Session setup script", exact: true }).click();
      await expect(form.getByRole("textbox", { name: "Session setup script" })).toHaveValue("mkdir -p checkout");
    } else if (name.startsWith("sampler_")) {
      await expect(form.getByRole("combobox", { name: "Environment", exact: true })).toHaveAttribute(
        "placeholder",
        "None"
      );
    }
    await capture({ checkpoint: "full" });
    await capture({ checkpoint: "form", target: form });
  });
}

for (const [name, preset, reason] of [
  ["codex_missing_environment", "test-codex", "Choose an existing Environment."],
  ["sampler_setup_preset_missing_environment", "test-sampler-with-setup", "This preset requires an Environment"],
] as const) {
  visual(name, desktop, async (page, capture) => {
    await page.evaluate(() => window.newSessionPage.seedNewSessionPresets());
    await mount(page, "/sessions/new?preset=" + preset);
    const form = page.getByRole("region", { name: "New session" });
    await expect(form.getByRole("status").filter({ hasText: reason })).toBeVisible();
    await expect(form.getByText("Say where to work in the standing instructions.", { exact: true })).toBeHidden();
    await expect(form.getByRole("textbox", { name: "Working directory" })).toBeHidden();
    await expect(form.getByRole("button", { name: "Session setup script", exact: true })).toBeHidden();
    await capture({ checkpoint: "form", target: form });
  });
}
