import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual } from "../../../../../testing/frontend_visual/visual_page";
import type {} from "./session_viewer.fixture";
import { height, scrollTranscriptTo } from "./transcript";
import { BOTH, captureApp, DESKTOP, PHONE } from "./viewports";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

for (const [id, viewport] of [
  ["desktop-light", DESKTOP],
  ["desktop-dark", { ...DESKTOP, colorScheme: "dark" }],
  ["mobile-light", PHONE],
] as const) {
  visual(`test_conversation[${id}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.sessionViewer.mountConversation());
    await expect(page.locator('[aria-label="Session history"]')).toBeAttached();
    await expect(page.locator('[data-fold-kind="tool-run"][data-tool-count="5"]')).toBeAttached();
    await expect(page.locator('[data-fold-kind="tool-run"] button').first()).toBeAttached();
    await captureApp(page, capture);
  });
}

for (const [id, viewport] of BOTH) {
  visual(`test_unpaired[${id}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.sessionViewer.mountUnpaired());
    await expect(page.getByRole("alert")).toContainText("Claude is not paired");
    await expect(page.getByRole("link", { name: "Pair with Claude" })).toHaveAttribute("href", "/sync");
    await captureApp(page, capture);
  });

  visual(`test_peer_hold[${id}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.sessionViewer.mountPeerHold());
    await expect(page.locator('[data-fold-kind="peer-message"][data-peer-from="plan-agent"]')).toBeAttached();
    await expect(page.locator('[data-fold-kind="peer-hold"][data-peer-state="held"]')).toBeAttached();
    await expect(page.locator('[data-fold-kind="peer-hold"][data-peer-state="dropped"]')).toBeAttached();
    await captureApp(page, capture);
  });

  visual(`test_peer_message[${id}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.sessionViewer.mountPeerMessage());
    await expect(
      page.locator('[data-fold-kind="peer-message"][data-peer-from="review-agent"][data-peer-handback="true"]')
    ).toBeAttached();
    await captureApp(page, capture);
  });

  visual(`test_local_commands[${id}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.sessionViewer.mountLocalCommands());
    await expect(page.locator('[data-fold-kind="context"][data-context-model="claude-sonnet-4-5"]')).toBeAttached();
    await expect(page.locator('[data-fold-kind="stats"][data-stats-state="data"]')).toBeAttached();
    await expect(page.locator('[data-fold-kind="usage"]')).toBeAttached();
    await expect(page.locator('[data-fold-kind="status"]')).toBeAttached();
    await captureApp(page, capture);
  });

  visual(`test_markdown_is_sanitized[${id}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.sessionViewer.mountMarkdown());
    const user = page.locator('[data-message-role="user"] .ui-markdown');
    const assistant = page.locator('[data-message-role="assistant"] .ui-markdown');
    await expect(user.locator("ul").first()).toBeAttached();
    await expect(user.locator("table").first()).toBeAttached();
    await expect(assistant.locator("h2").first()).toBeAttached();
    await expect(assistant.locator('a[href^="https://"]').first()).toBeAttached();
    await expect(assistant.locator(".ui-code-block .cm-editor").first()).toBeAttached();
    const markdown = user.or(assistant);
    await expect(markdown.locator("script, img, [onclick], [onerror]")).toHaveCount(0);
    const targets = await markdown
      .locator("a")
      .evaluateAll((links) => links.map((link) => link.getAttribute("href") ?? ""));
    expect(targets.filter((target) => /^(javascript|data):/i.test(target))).toEqual([]);
    expect(await page.evaluate(() => window.__sessionMarkdownFixtureExecuted)).toBeUndefined();
    await captureApp(page, capture);
  });

  visual(`test_narration[${id}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.sessionViewer.mountNarration());
    const narration = page.locator('[data-fold-kind="narration"]');
    await expect(narration).toBeVisible();
    await scrollTranscriptTo(narration);
    await captureApp(page, capture);
  });

  for (const expanded of [false, true]) {
    visual(`test_completed_activity[${expanded ? "expanded" : "collapsed"}-${id}]`, viewport, async (page, capture) => {
      const { title, detail } = await page.evaluate(() => window.sessionViewer.mountLongCommand());
      const activity = page
        .locator('[data-fold-kind="activity"]')
        .filter({ has: page.locator("summary").filter({ hasText: title }) });
      await expect(activity).toBeAttached();
      expect(await height(activity)).toBeLessThanOrEqual(28);
      if (expanded) {
        await activity.locator("summary").click();
        await expect(activity).toHaveAttribute("open", "");
        await expect(activity.locator("[data-activity-title]")).toHaveText(title);
        await expect(activity.locator("[data-activity-title]")).toBeVisible();
        await expect(activity.locator("[data-activity-detail]")).toHaveText(detail);
        await expect(activity.locator("[data-activity-detail]")).toBeVisible();
      }
      await scrollTranscriptTo(activity);
      await captureApp(page, capture);
    });
  }
}
