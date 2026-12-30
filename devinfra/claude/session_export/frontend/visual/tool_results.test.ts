import { expect } from "playwright/test";
import { vi } from "vitest";
import type { Page } from "playwright";
import { visual } from "../../../../../testing/frontend_visual/visual_page";
import type {} from "./tool_results.fixture";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

// The space left for a tool row in the desktop and phone transcript panes.
const PANES = [
  ["desktop", { width: 796, height: 800, scale: 1 }],
  ["mobile", { width: 324, height: 900, scale: 1 }],
] as const;

async function openRun(page: Page, detail: string, result: string) {
  const run = page.locator('[data-fold-kind="tool-run"]');
  await run.getByRole("button").click();
  await expect(run.locator(detail)).toBeVisible();
  await expect(run.locator(result)).toBeVisible();
  return run;
}

for (const [pane, viewport] of PANES) {
  visual(`test_image_result[${pane}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.toolResults.mountImageResult());
    const run = await openRun(page, '[data-tool-name="Read"]', "[data-tool-output-image]");
    await capture({ target: run, clearHover: true });
  });

  visual(`test_file_result[${pane}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.toolResults.mountFileResult());
    const run = await openRun(page, '[data-tool-file-path="src/session-viewer.ts"]', "[data-tool-file-preview]");
    await expect(run.locator("[data-tool-file-content] .cm-content")).toContainText(
      "export function compactPreview(value: string): string {"
    );
    await capture({ target: run, clearHover: true });
  });

  visual(`test_subagent[${pane}]`, viewport, async (page, capture) => {
    await page.evaluate(() => window.toolResults.mountSubagent());
    const run = await openRun(
      page,
      '[data-subagent-activity][data-subagent-tool-count="2"]',
      '[data-subagent-latest-tool="Grep"]'
    );
    await capture({ target: run, clearHover: true });
  });
}
