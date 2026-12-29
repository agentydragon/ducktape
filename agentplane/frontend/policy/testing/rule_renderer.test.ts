import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual, mobile, desktop } from "../../../../testing/frontend_visual/visual_page";

declare global {
  interface Window {
    mountPolicyRuleGallery(): void;
  }
}
vi.setConfig({ testTimeout: 60000 });
for (const [name, screen] of [
  ["desktop", desktop],
  ["mobile", mobile],
  ["tooltip_340", { ...desktop, width: 372, height: 915 }],
] as const) {
  visual("test_policy_rule_renderer_gallery[" + name + "]", screen, async (page, capture, viewport) => {
    await page.evaluate(() => window.mountPolicyRuleGallery());
    await expect(page.getByRole("heading", { name: "PolicySet rule renderer gallery" })).toBeVisible();
    const groups = page.locator("[data-policy-rule-group]");
    await expect(groups).toHaveCount(6);
    const groupCases = [
      ["Compact rule previews", 19, "policy_rule_compact_previews"],
      ["Egress and Action rules", 9, "policy_rule_egress_actions"],
      ["Session inbox and environment rules", 4, "policy_rule_sessions_environments"],
      ["Session and storage access", 2, "policy_rule_session_storage"],
      ["Git rules", 3, "policy_rule_git"],
      ["PostgreSQL rules", 1, "policy_rule_postgres"],
    ] as const;
    for (const [index, [heading, count, screenshot]] of groupCases.entries()) {
      const group = groups.nth(index);
      await expect(group.getByRole("heading", { name: heading })).toBeVisible();
      await expect(group.locator("[data-rule-card]")).toHaveCount(count);
      await capture({ target: group, checkpoint: `${screenshot}_${viewport.width}` });
    }
    const exactActions = groups.nth(1).locator('[data-rule-card="Exact Actions"]');
    await exactActions.getByRole("button", { name: "Show JSON" }).click();
    await expect(exactActions.getByRole("button", { name: "Hide JSON" })).toBeVisible();
    await expect(exactActions.locator(".ui-code-block")).toBeVisible();
    await capture({ target: exactActions, checkpoint: `policy_rule_exact_actions_json_${viewport.width}` });
  });
}
