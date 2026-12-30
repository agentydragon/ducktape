import type {} from "./reasoning.fixture";
import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { desktop, mobile, visual } from "../../../../testing/frontend_visual/visual_page";

vi.setConfig({ testTimeout: 30000 });

const linked =
  "The [projection path](https://example.test/projection) may explain this result. I should **verify it** before " +
  "adding a retry or changing client behavior. The latest observations still disagree, so I need to compare the " +
  "source payload with its projected row before changing the client.";
const previewSelector = ".transcript-step-preview .ui-markdown--single-line";

async function mount(page: Page, steps: Parameters<Window["mountReasoning"]>[0]) {
  await page.evaluate((steps) => window.mountReasoning(steps), steps);
  if (steps.length > 1) {
    await page
      .locator(".ui-disclosure-summary[aria-expanded='false']")
      .filter({ hasText: /tool call/i })
      .first()
      .click();
    await expect(page.locator(".transcript-step-details").first()).toBeVisible();
  }
  const row = page
    .locator(".transcript-step-details")
    .filter({ has: page.locator(".transcript-step-title:text-is('Reasoning')") });
  return { row, summary: row.locator(".ui-disclosure-summary").first(), target: page.getByTestId("history-row-frame") };
}

for (const colorScheme of ["light", "dark"] as const) {
  for (const [screen, size] of Object.entries({ desktop, mobile })) {
    const variant = `[${colorScheme}-${screen}]`;
    const viewport = { ...size, colorScheme };
    visual("test_reasoning_inside_tool_run" + variant, viewport, async (page, capture) => {
      const { row, summary, target } = await mount(page, [
        {
          tool: "Read",
          arguments: { path: "README.md" },
          output: "# test-repository\n\nRepository instructions are available.",
        },
        (
          "I will compare the projected row with its source payload. **The streamed body must retain its Markdown " +
          "formatting** while the one-line preview clips what does not fit. I will verify the fetch path and " +
          "expanded content before changing behavior. "
        ).repeat(2),
      ]);
      const size = await row.locator(".transcript-step-title").evaluate((el) => getComputedStyle(el).fontSize);
      await expect(row.locator(".ui-markdown--single-line")).toHaveCSS("font-size", size);
      await summary.click();
      await expect(row.locator(".ui-disclosure-panel .ui-markdown")).toBeVisible();
      await capture({ target, clearHover: true });
    });
    visual("test_consecutive_reasoning_group_inside_tool_run" + variant, viewport, async (page, capture) => {
      const { target } = await mount(page, [
        { tool: "Bash", arguments: { command: "agentplane actions submit sandbox/exec" } },
        "",
        "",
        "",
        { tool: "Bash", arguments: { command: "agentplane actions submit kubernetes_admin/pods_log" } },
      ]);
      const group = page.locator(".transcript-steps").first().locator(":scope > .ui-collapsible-card").nth(1);
      const summary = group.locator(".ui-disclosure-summary").first();
      await expect(summary).toHaveAttribute("aria-expanded", "false");
      await expect(group.locator(".transcript-step-title")).toHaveText("Reasoning");
      await expect(group.locator(previewSelector)).toBeAttached();
      await capture({ target, clearHover: true });
      await summary.click();
      await expect(summary).toHaveAttribute("aria-expanded", "true");
      await expect(group.locator(".ui-disclosure-panel .transcript-step-title")).toHaveText([
        "Reasoning",
        "Reasoning",
        "Reasoning",
      ]);
      await capture({ target, clearHover: true, checkpoint: "reasoning_items" });
    });
  }
}

visual("test_session_standalone_reasoning", desktop, async (page, capture) => {
  const text = "Weighing which path to try next.";
  const { target } = await mount(page, [text]);
  await expect(target.locator(previewSelector)).toHaveText(text);
  await capture({ target });
});
visual("test_session_standalone_reasoning_preview[mobile]", mobile, async (page, capture) => {
  const { summary, target } = await mount(page, [linked]);
  await expect(summary).toContainText("projection path");
  await expect(summary.locator("a")).toHaveCount(0);
  await capture({ target });
});
visual("test_standalone_reasoning_opens_session_standalone_reasoning_open", desktop, async (page, capture) => {
  const { row, summary, target } = await mount(page, [linked]);
  await summary.click();
  await expect(summary).toHaveAttribute("aria-expanded", "true");
  await expect(row.locator(".ui-disclosure-panel .ui-markdown")).toBeVisible();
  await expect(row.locator('a[href="https://example.test/projection"]')).toHaveText("projection path");
  await capture({ target, clearHover: true });
});
visual("test_standalone_reasoning_compact_markdown_and_code_fence", "both", async (page, capture) => {
  const markdown = `> Check

| State | Count |
| --- | --- |
| Ready | 2 |

- Parsed
- Complete

\`\`\`python
def greet(name: str) -> str:
    return f"Hello, {name}!"
\`\`\`

The complete result remains available when expanded.`;
  const { row, summary, target } = await mount(page, [markdown]);
  const preview = row.locator(previewSelector);
  await expect(summary).toHaveAttribute("aria-expanded", "false");
  await expect(preview.locator(".ui-code-inline")).toBeAttached();
  for (const text of ["> Check", "State | Count ; Ready | 2", "• Parsed • Complete"])
    await expect(preview).toContainText(text);
  await capture({ target });
  await summary.click();
  await expect(summary).toHaveAttribute("aria-expanded", "true");
  await expect(row.locator(".ui-disclosure-panel .ui-markdown")).toBeVisible();
  await expect(row.locator(".ui-code-block .cm-content")).toBeAttached();
  await capture({ target, checkpoint: "expanded", clearHover: true });
});

visual("test_tool_image_output", desktop, async (page, capture) => {
  const { target } = await mount(page, [
    {
      tool: "Read",
      arguments: { path: "palette.png" },
      outputPartsJson: true,
      output: JSON.stringify([
        { text: "Palette:" },
        {
          png: "iVBORw0KGgoAAAANSUhEUgAAAGAAAAAwCAIAAABhdOiYAAAAbklEQVR4nO3QQRHAIAADMMxgBUHIQBCqEDEXax+5i4KMuU+Vd1eVER8RJEiQoCLxEUGCBAkqIkiQIEGCBAkSJKhEfESQIEGCiggSJEiQIEGCBAkqER8RJEiQoCKCBAkSJEiQIEGCSsRHBAkS9KcPoeBSlhKxAoEAAAAASUVORK5CYII=",
        },
        { text: "Two colors." },
      ]),
    },
  ]);
  await target.locator(".ui-disclosure-summary").first().click();
  const image = target.getByAltText("Tool result");
  await expect(image).toHaveJSProperty("naturalWidth", 96);
  await capture({ target, clearHover: true });
});
