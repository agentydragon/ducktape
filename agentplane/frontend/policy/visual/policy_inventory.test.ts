import { expect } from "playwright/test";
import type { Locator } from "playwright";
import { vi } from "vitest";
import { appMount, visual } from "../../../../testing/frontend_visual/visual_page";
import type {} from "./policy_inventory.fixture";

vi.setConfig({ testTimeout: 60000 });

const mount = appMount((route) => window.grants.mountRoute(route));
async function openPolicySet(section: Locator, name: string) {
  await section.getByRole("button", { name, exact: true }).first().click();
  const details = section.page().getByRole("dialog", { name: "Policy set: " + name });
  await expect(details).toBeVisible();
  await expect(section.page().getByRole("tooltip")).toHaveCount(0);
  await details.scrollIntoViewIfNeeded();
  return details;
}
visual("test_identity_dense_grants", "both", async (page, capture) => {
  await page.evaluate(() => window.grants.addRealisticPolicyGrants());
  await mount(page, "/identities/coder-identity");
  // The page opens on the first kind of rule in force.
  const egress = page.getByRole("tabpanel", { name: "Egress" });
  await expect(
    egress.locator(".policy-set-rule-source").getByRole("button", { name: "coder-baseline" }).first()
  ).toBeVisible();
  expect(await page.locator("#app").evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  await capture({ target: page.locator("#app") });
  await page.getByRole("tab", { name: "Policy sets" }).click();
  const sets = page.getByRole("list", { name: "Effective policy sets" });
  await expect(sets.getByRole("button", { name: "send-to-coders", exact: true })).toBeVisible();
  await expect(
    sets.getByRole("button", { name: "kubernetes-account-shared-diagnostics-for-coding-environments", exact: true })
  ).toBeVisible();
  await capture({ target: page.locator("#app"), checkpoint: "policy-sets" });
  const selected = sets.getByRole("button", { name: "rerun-failed-jobs", exact: true });
  if (page.viewportSize()!.width >= 600) {
    await selected.hover();
    await expect(page.getByRole("tooltip").filter({ hasText: "rerun-failed-jobs" })).toBeVisible();
    await capture({ checkpoint: "policy-set-preview" });
  }
  const details = await openPolicySet(sets, "rerun-failed-jobs");
  await expect(details.locator(".policy-rule-schema")).toContainText('run_id type: "integer" · minimum: 1');
  await capture({ target: page.locator("#app"), checkpoint: "policy-set-details" });
  const raw = details.getByRole("switch", { name: "Raw", exact: true });
  await raw.press("Space");
  await expect(raw).toBeChecked();
  const rawPolicySet = details.getByRole("region", { name: "Raw policy set" });
  await rawPolicySet.scrollIntoViewIfNeeded();
  await expect(rawPolicySet.locator(".ui-code-block .cm-content")).toContainText("argumentSchema");
  await capture({ target: page.locator("#app"), checkpoint: "policy-set-json" });
  await details.getByRole("button", { name: "Close policy set details" }).click();
  const baseline = await openPolicySet(sets, "coder-baseline");
  await expect(baseline.getByRole("heading", { name: "Egress 5" })).toBeVisible();
  await expect(baseline.getByRole("img", { name: "All 5 egress rules resolve" })).toBeVisible();
  await capture({ target: page.locator("#app"), checkpoint: "policy-set-mixed-kinds" });
  await baseline.getByRole("button", { name: "Close policy set details" }).click();
  const kubernetes = await openPolicySet(sets, "kubernetes-coder");
  const credential = kubernetes.locator(".policy-rule-credential");
  await expect(credential).toHaveText("harness-kube-tokenas agentplane-visual/kube-reader");
  await capture({ target: page.locator("#app"), checkpoint: "policy-set-credential" });
  await credential.hover();
  await expect(page.getByRole("tooltip")).toContainText("Authorization: Bearer ‹credential›");
  await capture({ target: page.locator("#app"), checkpoint: "policy-set-credential-hover" });
  await page.mouse.move(0, 0);
  await kubernetes.getByRole("button", { name: "Close policy set details" }).click();
  await page.getByRole("tab", { name: "Bindings" }).click();
  const section = page.getByRole("region", { name: "Bindings for coder-identity" });
  await expect(section.getByText("coder-identity-owned")).toBeVisible();
  await expect(section.getByText("coder-identity-extra")).toBeVisible();
  await expect(section.getByText("send-to-coders").filter({ visible: true })).toBeVisible();
  await section.scrollIntoViewIfNeeded();
  await capture({ target: page.locator("#app"), checkpoint: "bindings" });
  await openPolicySet(section, "packages");
  await capture({ target: page.locator("#app"), checkpoint: "binding-policy-set-details" });
});

visual("test_environment_dense_grants", "both", async (page, capture) => {
  await page.evaluate(() => window.grants.addRealisticPolicyGrants());
  await page.evaluate(() => window.grants.bindEnvironmentIdentity("ready-environment", "coder-identity"));
  await mount(page, "/environments/ready-environment?tab=identity");
  const panel = page.getByRole("tabpanel", { name: "Identity" });
  await expect(panel.getByText("ready-environment-coder-grant")).toBeVisible();
  for (const name of ["github-agent", "rerun-failed-jobs"]) {
    await expect(panel.getByText(name).filter({ visible: true }).first()).toBeVisible();
  }
  await capture({ target: page.locator("#app") });
  await openPolicySet(panel, "github-agent");
  await capture({ target: page.locator("#app"), checkpoint: "policy-set-details" });
});

visual("sampler_launch_with_dense_identity_grants", "both", async (page, capture) => {
  await page.evaluate(() => {
    window.grants.addRealisticPolicyGrants();
    window.grants.modelFlags.set("centralSamplerEnabled");
  });
  await mount(page, "/sessions/new");
  const section = page.getByRole("region", { name: "New session" });
  const identity = section.getByRole("combobox", { name: "Existing Identity" });
  await expect(identity).toBeVisible();
  await identity.click();
  await page.getByRole("option", { name: "coder-identity", exact: true }).click();
  await expect(section.getByRole("list", { name: "Effective policy sets" })).toBeVisible();
  await expect(section.getByRole("button", { name: "send-to-coders", exact: true })).toBeVisible();
  await section.scrollIntoViewIfNeeded();
  await capture({ target: page.locator("#app") });
  await openPolicySet(section, "basic");
  await capture({ target: page.locator("#app"), checkpoint: "policy-set-details" });
});

visual("test_connection_dense_caller_grants", "both", async (page, capture) => {
  await page.evaluate(() => window.grants.addRealisticPolicyGrants());
  await page.evaluate(() => window.grants.mountConnections());
  await page.getByRole("button", { name: "View grants", exact: true }).first().click();
  const section = page.getByRole("region", { name: "Grants for personal" });
  await expect(section.getByText("personal-coder-grants")).toBeVisible();
  await expect(section.getByText("send-to-coders").filter({ visible: true })).toBeVisible();
  await section.scrollIntoViewIfNeeded();
  await capture({ target: page.locator(".mantine-Modal-content") });
  const details = await openPolicySet(section, "send-to-coders");
  await capture({ target: details, checkpoint: "policy-set-details" });
});

visual("test_identity_actions_in_force", "both", async (page, capture) => {
  await page.evaluate(() => window.grants.addRealisticPolicyGrants());
  await mount(page, "/identities/coder-identity?tab=actions");
  const panel = page.getByRole("tabpanel", { name: "Actions", exact: true });
  const github = panel.locator("[data-action-group=github]");
  // The three github-public-read rules list the same Actions, so they share a row.
  await expect(github.getByText("github-public-read", { exact: true })).toHaveCount(1);
  await expect(github.getByRole("button", { name: "+9 more" })).toBeVisible();
  await capture({ target: page.locator("#app") });
});

visual("test_identity_merges_rules_two_sets_hold", "both", async (page, capture) => {
  await page.evaluate(() => window.grants.addRealisticPolicyGrants());
  await mount(page, "/identities/coder-identity");
  const egress = page.getByRole("tabpanel", { name: "Egress" });
  const shared = egress.locator(".policy-set-rule").filter({ hasText: "visual-results" });
  await expect(shared.locator(".policy-set-rule-source")).toHaveText("coder-baseline #4 · visual-results #0");
  await shared.getByRole("button", { name: "visual-results" }).click();
  const details = page.getByRole("dialog", { name: "Policy set: visual-results" });
  await expect(details).toBeVisible();
  await capture({ target: page.locator("#app"), checkpoint: "policy-set-from-rule" });
});

visual("test_dense_policy_pills_share_compact_spacing", "both", async (page, capture) => {
  await page.evaluate(() => window.grants.addRealisticPolicyGrants());
  await mount(page, "/identities/coder-identity?tab=sets");

  const measuredGap = (list: Locator) =>
    list.evaluate((element) => {
      const { rowGap, columnGap } = getComputedStyle(element);
      return [rowGap, columnGap];
    });
  const sets = page.getByRole("list", { name: "Effective policy sets" });
  await expect(sets.getByRole("button", { name: "send-to-coders", exact: true })).toBeVisible();
  await capture({ target: sets, checkpoint: "policy-sets" });
  const policySetGap = await measuredGap(sets);

  await page.getByRole("tab", { name: "Bindings" }).click();
  const owned = page.getByRole("row").filter({ hasText: "coder-identity-owned" });
  const badge = owned.getByRole("button", { name: "send-to-coders", exact: true }).filter({ visible: true });
  await expect(badge).toBeVisible();
  const list = badge.locator("..");
  expect(policySetGap).toEqual(await measuredGap(list));
  await capture({ target: owned, checkpoint: "binding-policy-sets" });
});

visual("test_binding_title_leaves_policy_sets_the_full_row", "both", async (page, capture) => {
  await page.evaluate(() => window.grants.addRealisticPolicyGrants());
  await mount(page, "/identities/coder-identity?tab=bindings");
  const row = page.getByRole("row").filter({ hasText: "coder-identity-owned" });
  const status = row.getByRole("img").first();
  const revoke = row.getByRole("button", { name: "Revoke coder-identity-owned", exact: true });
  const firstBadge = row.getByRole("button", { name: "basic", exact: true });
  const lastBadge = row.getByRole("button", { name: "ssh-reads", exact: true });
  await expect(row.getByRole("cell")).toHaveCount(1);
  for (const control of [status, revoke, firstBadge, lastBadge]) await expect(control).toBeVisible();
  const [statusBox, revokeBox, firstBox] = await Promise.all(
    [status, revoke, firstBadge].map((control) => control.boundingBox())
  );
  expect(firstBox!.y).toBeGreaterThan(statusBox!.y + statusBox!.height);
  expect(firstBox!.y).toBeGreaterThan(revokeBox!.y + revokeBox!.height);
  expect(Math.abs(firstBox!.x - statusBox!.x)).toBeLessThanOrEqual(4);
  await capture({ target: row });
});
