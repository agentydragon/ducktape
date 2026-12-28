import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { desktop, visual } from "../../../testing/frontend_visual/visual_page";
import type * as identityControls from "./environment_identity_controls";

vi.setConfig({ testTimeout: 30000 });

declare global {
  interface Window {
    identityControls: typeof identityControls;
  }
}

async function identityPanel(page: Page, state: "ready" | "suspended") {
  await page.evaluate(
    (state) => window.identityControls.mountApp("/environments/" + state + "-environment?tab=status"),
    state
  );
  return page.getByRole("region", { name: "Environment identity" });
}

async function editor(page: Page) {
  const panel = await identityPanel(page, "suspended");
  await expect(panel.getByText("At last check, no retained credential named an Identity.")).toBeVisible();
  const select = panel.getByRole("combobox", { name: "Identity for next start" });
  await expect(select).toBeEnabled();
  return { panel, select, change: panel.getByRole("button", { name: "Change identity" }) };
}

visual("test_running_environment_shows_identity_without_change", "both", async (page, capture) => {
  const panel = await identityPanel(page, "ready");
  await expect(panel.getByText("Credential at last check: environment-policy-identity")).toBeVisible();
  await expect(panel.getByRole("button", { name: "Change identity" })).toHaveCount(0);
  await capture({ target: panel });
});

visual("test_stopped_environment_can_change_identity", "both", async (page, capture) => {
  const { panel, select, change } = await editor(page);
  await capture({ target: panel, checkpoint: "stopped_identity_editor" });
  await select.click();
  await page.getByRole("option", { name: "unreferenced-identity" }).click();
  await expect(panel.getByText("The next identity can read anything earlier agents left")).toBeVisible();
  await capture({ target: panel, checkpoint: "stopped_identity_change_warning" });
  await change.click();
  await expect(panel.getByText("Current: unreferenced-identity")).toBeVisible();
  await capture({ target: panel, checkpoint: "stopped_identity_changed" });
});

visual("test_running_environment_identity_change_is_refused", desktop, async (page) => {
  await identityPanel(page, "ready");
  const result = await page.evaluate(async () => {
    try {
      await window.identityControls.setEnvironmentIdentity(
        { name: "ready-environment", uid: "0f9c1d2e-0000-4000-8000-00000000a1b2" },
        { name: "unreferenced-identity", uid: "unreferenced-uid" }
      );
    } catch (error) {
      if (error instanceof Error && "code" in error && "rawMessage" in error)
        return { code: error.code, message: error.rawMessage };
      throw error;
    }
    return null;
  });
  expect(result).toEqual({ code: 9, message: "spec.identity changes only while nothing runs" });
});

visual("test_stopped_environment_shows_session_refusal", desktop, async (page, capture) => {
  const { panel, select, change } = await editor(page);
  await select.click();
  await page.getByRole("option", { name: "credential-referenced-identity" }).click();
  await change.click();
  await expect(panel.getByRole("alert").filter({ hasText: "session-001" })).toBeVisible();
  await capture({ target: panel, checkpoint: "stopped_identity_session_refusal" });
});

visual("test_stop_state_changes_during_save_keeps_refusal_visible", desktop, async (page, capture) => {
  const { panel, select, change } = await editor(page);
  await select.click();
  await page.getByRole("option", { name: "git-origin-identity" }).click();
  await change.click();
  await expect(select).toHaveCount(0);
  await expect(panel.getByRole("alert").filter({ hasText: "nothing runs" })).toBeVisible();
  await capture({ target: panel, checkpoint: "identity_race_refusal" });
});
