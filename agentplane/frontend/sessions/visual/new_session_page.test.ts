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
  ["sampler_opened_from_environment", desktop, "preset=test-existing&environment=", "Central sampler"],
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
    if (harness === "Central sampler") await expect(workspaceHint).toBeVisible();
    else await expect(workspaceHint).toBeHidden();
    if (name.includes("new_identity")) {
      await expect(form.getByRole("textbox", { name: "New Identity name" })).toBeVisible();
    } else {
      await expect(form.getByRole("link", { name: "referenced-identity", exact: true })).toBeVisible();
    }
    if (harness === "Central sampler") {
      await expect(form.getByRole("combobox", { name: "Environment", exact: true })).toHaveCount(0);
      await expect(form.getByRole("textbox", { name: "Working directory" })).toHaveCount(0);
      await expect(form.getByRole("button", { name: "Session setup script", exact: true })).toHaveCount(0);
    }
    await capture({ checkpoint: "full" });
    await capture({ checkpoint: "form", target: form });
  });
}

visual("codex_missing_environment", desktop, async (page, capture) => {
  await page.evaluate(() => window.newSessionPage.seedNewSessionPresets());
  await mount(page, "/sessions/new?preset=test-codex");
  const form = page.getByRole("region", { name: "New session" });
  await expect(form.getByRole("status").filter({ hasText: "Choose an existing Environment." })).toBeVisible();
  await expect(form.getByText("Say where to work in the standing instructions.", { exact: true })).toBeHidden();
  await expect(form.getByRole("textbox", { name: "Working directory" })).toBeHidden();
  await expect(form.getByRole("button", { name: "Session setup script", exact: true })).toBeHidden();
  await capture({ checkpoint: "form", target: form });
});
