import type {} from "./rule_renderer.fixture";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual, mobile, desktop } from "../../../../testing/frontend_visual/visual_page";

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
    await expect(groups).toHaveCount(2);
    const previews = groups.nth(0);
    await expect(previews.locator("[data-rule-card]")).toHaveCount(19);
    await capture({ target: previews, checkpoint: `policy_rule_compact_previews_${viewport.width}` });
    const list = groups.nth(1);
    await expect(list.locator("[data-rule-index]")).toHaveCount(19);
    await expect(list.getByRole("img", { name: "Does not grant egress" })).toBeVisible();
    await capture({ target: list, checkpoint: `policy_rule_list_${viewport.width}` });
  });
}
