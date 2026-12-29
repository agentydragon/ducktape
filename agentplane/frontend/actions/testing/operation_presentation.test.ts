import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual, desktop } from "../../../../testing/frontend_visual/visual_page";

vi.setConfig({ testTimeout: 90000 });
declare global {
  interface Window {
    mountOperations(): void;
  }
}
visual("test_action_payloads_share_operation_surfaces", "both", async (page, capture, viewport) => {
  await page.evaluate(() => window.mountOperations());
  const panel = page.locator("#operation-presentation-surface");
  const manifestHeading = panel
    .locator("[data-operation-heading]:visible")
    .filter({ hasText: new RegExp("^Applied manifest$") });
  await expect(manifestHeading).toBeVisible();
  await expect(panel.getByRole("button", { name: "Show all 24 lines" })).toBeVisible();
  await expect(panel.getByText("Recorded data", { exact: true })).toBeVisible();
  await expect(panel.locator(".agentplane-output-disclosure .cm-line").first()).toHaveText(
    "hello from the selected container"
  );
  await expect(panel.locator(".cm-ui-special-char")).toContainText("ZWSP");
  const sections = await panel.locator(".agentplane-operation-section").evaluateAll((elements) =>
    elements.map((element) => {
      const style = getComputedStyle(element);
      const code = element.querySelector(".ui-code-block");
      return {
        padding: style.paddingLeft,
        border: style.borderLeftWidth,
        codeBorder: code && getComputedStyle(code).borderLeftWidth,
      };
    })
  );
  expect(sections.length).toEqual(5);
  expect(sections.every((section) => section.padding !== "0px")).toBeTruthy();
  const borderWidths = sections.map((section) => Number.parseFloat(section.border));
  const framedWidths = [0, 2, 3, 4].map((index) => borderWidths[index]);
  expect(borderWidths[1]).toEqual(0);
  expect(framedWidths.every((width) => width > 0)).toBeTruthy();
  expect(Math.max(...framedWidths) - Math.min(...framedWidths) <= 0.01).toBeTruthy();
  expect(sections.every((section) => [null, "0px"].includes(section.codeBorder))).toBeTruthy();
  await capture({ target: panel, checkpoint: `action_operation_surfaces_${viewport.width}` });
  const output = panel.locator(".agentplane-output-disclosure");
  const toggle = output.getByRole("button").first();
  const editor = output.locator(".ui-code-block-container");
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await expect(editor).toHaveCount(0);
  await expect(output.locator(".ui-code-block-placeholder")).toBeAttached();
  await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
  await expect(editor).toHaveCount(0);
  await page.evaluate(() => window.scrollTo(0, 0));
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(editor).toBeAttached();
  await expect(editor.locator(".cm-line").first()).toHaveText("hello from the selected container");
  const lines = await editor.locator(".cm-line").allTextContents();
  expect(lines).toEqual(["hello from the selected container", ""]);
  const selected = await editor
    .locator(".cm-line")
    .first()
    .evaluate((line) => {
      const selection = window.getSelection();
      const range = document.createRange();
      range.selectNodeContents(line);
      selection?.removeAllRanges();
      selection?.addRange(range);
      return selection?.toString();
    });
  expect(selected).toEqual("hello from the selected container");
});

for (const [id0, screen] of [["desktop", desktop]] as const) {
  visual(
    "test_action_code_releases_and_remounts_with_current_width" + "[" + id0 + "]",
    screen,
    async (page, capture, viewport) => {
      await page.evaluate(() => window.mountOperations());
      const sample = page.locator("#parked-code-section");
      const editor = sample.locator(".ui-code-block-container");
      await sample.scrollIntoViewIfNeeded();
      await expect(editor.locator(".ui-code-block")).toBeAttached();
      const initialHeight = await editor.evaluate((element) => element.getBoundingClientRect().height);
      await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
      const placeholder = sample.locator(".ui-code-block-placeholder");
      await expect(placeholder).toBeAttached();
      const parkedHeight = await placeholder.evaluate((element) => element.getBoundingClientRect().height);
      expect(Math.abs(parkedHeight - initialHeight) <= 1).toBeTruthy();
      await page.setViewportSize({ width: 360, height: viewport.height });
      await expect(placeholder).toBeAttached();
      expect(await placeholder.evaluate((element) => element.getBoundingClientRect().height)).toEqual(parkedHeight);
      await sample.scrollIntoViewIfNeeded();
      await expect(editor.locator(".ui-code-block")).toBeAttached();
      const resizedHeight = await editor.evaluate((element) => element.getBoundingClientRect().height);
      expect(resizedHeight > initialHeight + 100).toBeTruthy();
      const firstLine = editor.locator(".cm-line").first();
      const selected = await firstLine.evaluate((line) => {
        const selection = window.getSelection();
        const range = document.createRange();
        range.selectNodeContents(line);
        selection?.removeAllRanges();
        selection?.addRange(range);
        return selection?.toString();
      });
      expect(selected).toEqual(await firstLine.textContent());
    }
  );
}
