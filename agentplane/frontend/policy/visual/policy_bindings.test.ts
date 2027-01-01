import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { appMount, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./policy_bindings.fixture";

vi.setConfig({ testTimeout: 60000 });

const mount = appMount((route) => window.bindings.mountRoute(route));
async function openPolicySelector(page: Page) {
  const selector = page.getByRole("combobox", { name: "Policy sets", exact: true });
  await expect(selector).toBeEnabled();
  await selector.press("ArrowDown");
  await expect(page.getByRole("option", { name: /pypi/ })).toBeVisible();
  await expect(page.getByRole("option", { name: /test-basic/ })).toHaveCount(0);
  await page.mouse.move(0, 0);
  await waitForStable(page);
}
visual("test_identity_bindings", "both", async (page, capture) => {
  await mount(page, "/identities/environment-policy-identity?tab=bindings");
  await expect(page.getByRole("img", { name: "Binding has issues", exact: true })).toHaveCount(1);
  await expect(page.getByRole("img", { name: "Diagnostics pending", exact: true })).toHaveCount(1);
  const stale = page.getByRole("row").filter({ hasText: "ready-environment-stale-refusal" });
  await expect(stale.getByRole("img", { name: "Diagnostics pending", exact: true })).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_long_binding_title", "both", async (page, capture, viewport) => {
  await page.evaluate(() => window.bindings.mountLongBinding());
  const table = page.getByRole("table");
  const name = "test-build-artifact-publisher-for-repository-validation-and-package-signoffs";
  const title = table.getByText(name, { exact: true });
  const revoke = table.getByRole("button", { name: `Revoke ${name}`, exact: true });
  await expect(title).toBeVisible();
  await expect(revoke).toBeEnabled();
  await capture({ target: table });
  const titleBounds = (await title.boundingBox())!;
  const actionBounds = (await revoke.boundingBox())!;
  if (viewport.width < 600) {
    expect(actionBounds.y).toBeGreaterThanOrEqual(titleBounds.y + titleBounds.height);
  } else {
    expect(actionBounds.x).toBeGreaterThanOrEqual(titleBounds.x + titleBounds.width);
    expect(actionBounds.y).toBeLessThan(titleBounds.y + titleBounds.height);
  }
});

visual("test_identity_bindings_stale_refusal_hover", "both", async (page, capture) => {
  await mount(page, "/identities/environment-policy-identity?tab=bindings");
  await page.getByRole("img", { name: "Diagnostics pending", exact: true }).hover();
  await expect(page.getByRole("tooltip")).toContainText("judged generation 1");
  await capture({ target: page.locator("#app") });
});

visual("test_identity_bindings_rules", "both", async (page, capture) => {
  await mount(page, "/identities/environment-policy-identity?tab=bindings");
  const row = page.getByRole("row").filter({ hasText: "ready-environment-github-public" });
  const target = row.getByRole("button", { name: "github-public" });
  await target.focus();
  const preview = page.getByRole("tooltip");
  await expect(preview).toContainText("api.github.com");
  await capture({ target: page.locator("#app"), checkpoint: "effective-policy-set-preview" });
  await target.press("Enter");
  const details = page.getByRole("dialog", { name: "Policy set: github-public" });
  await expect(details).toContainText("api.github.com");
  await expect(details.getByRole("img", { name: "The egress rule resolves" })).toBeVisible();
  await capture({ target: page.locator("#app"), checkpoint: "identity-policy-set-details" });
  await details.getByRole("button", { name: "Close policy set details" }).click();
  await expect(details).toHaveCount(0);
  await target.press("Enter");
  await expect(details).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(details).toHaveCount(0);
});

visual("test_identity_policy_set_details", "both", async (page, capture) => {
  await mount(page, "/identities/environment-policy-identity?tab=sets");
  const sets = page.getByRole("list", { name: "Effective policy sets" });
  const target = sets.getByRole("button", { name: "github-public" });
  await target.focus();
  const preview = page.getByRole("tooltip");
  await expect(preview).toContainText("api.github.com");
  await capture({ target: page.locator("#app"), checkpoint: "identity-policy-set-preview" });
  await target.press("Enter");
  const details = page.getByRole("dialog", { name: "Policy set: github-public" });
  await expect(details).toContainText("api.github.com");
  await expect(details.getByRole("img", { name: "The egress rule resolves" })).toBeVisible();
  await capture({ target: page.locator("#app"), checkpoint: "effective-policy-set-details" });
  await details.getByRole("button", { name: "Close policy set details" }).click();
  await expect(details).toHaveCount(0);
});

visual("test_identity_bindings_refused_binding_hover", "both", async (page, capture) => {
  await mount(page, "/identities/environment-policy-identity?tab=bindings");
  await page.getByRole("img", { name: "Binding has issues", exact: true }).hover();
  await expect(page.getByRole("tooltip")).toContainText("KubernetesReady");
  await capture({ target: page.locator("#app") });
});

visual("test_policy_set_selector_hides_picked_option", "both", async (page, capture) => {
  await mount(page, "/environments?preset=test-coder");
  await expect(page.locator('.mantine-Pill-root:has-text("test-basic")').first()).toBeAttached();
  await openPolicySelector(page);
  await capture({ target: page.locator("#app") });
});

visual("test_environment_policy_grant_pick_updates_options", "both", async (page, capture) => {
  await mount(page, "/environments/ready-environment?tab=identity");
  await expect(page.getByRole("link", { name: "Manage Identity bindings" })).toBeVisible();
  await expect(page.locator("[data-action-group=github]").getByText("create_issue", { exact: true })).toBeVisible();
  await capture({ target: page.locator("#app"), checkpoint: "environment_identity" });
  await page.getByRole("link", { name: "Manage Identity bindings" }).click();
  await expect(page.getByRole("tab", { name: "Bindings" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("region", { name: "Bindings for environment-policy-identity" })).toBeVisible();
});
