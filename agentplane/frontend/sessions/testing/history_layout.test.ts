import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import { visual, desktop, mobile } from "../../../../testing/frontend_visual/visual_page";
import { IDLE_SESSION } from "./session_ids";
import type * as fixtures from "../../testing/app_fixtures";

import { scrollIntoToolOutput, toolCallIn, readAt, wheel, frames, holdingStill } from "./history_gestures";

declare global {
  interface Window {
    historyLayoutVisual: typeof fixtures;
  }
}
vi.setConfig({ testTimeout: 90000 });
async function mount(page: Page, route: string) {
  await page.evaluate((route) => window.historyLayoutVisual.mountApp(route), route);
  await expect(page.locator("#app > *").first()).toBeAttached();
}
async function summaryLabelLeft(heading: Locator) {
  const label = heading.locator(".ui-disclosure-summary-content");
  await expect(label).toBeVisible();
  const bounds = await label.boundingBox();
  if (!bounds) throw new Error("Missing bounds");
  return bounds.x;
}
async function firstCharacterLeft(block: Locator) {
  const line = block.locator(".cm-line").first();
  await expect(line).toBeVisible();
  return Number(
    await line.evaluate((line) => {
      const walker = document.createTreeWalker(line, NodeFilter.SHOW_TEXT);
      let text = walker.nextNode();
      while (text && !text.textContent) text = walker.nextNode();
      if (!text) throw new Error("code block has no text to measure");
      const range = document.createRange();
      range.setStart(text, 0);
      range.setEnd(text, 1);
      return range.getBoundingClientRect().left;
    })
  );
}
async function selectCommandLine(page: Page, command: Locator, lineText: string) {
  const line = command.locator(".cm-line").filter({ hasText: lineText });
  await expect(line).toHaveCount(1);
  await line.evaluate((line) => {
    const range = document.createRange();
    range.selectNodeContents(line);
    const selection = window.getSelection();
    if (!selection) throw new Error("the document has no text selection");
    selection.removeAllRanges();
    selection.addRange(range);
  });
  expect(await page.evaluate(() => window.getSelection()?.toString())).toEqual(lineText);
}
visual("test_opening_wrapped_output_never_lays_out_an_oversized_preview", desktop, async (page, capture) => {
  await page.evaluate(() => window.historyLayoutVisual.wrappedOutputHistory());
  await mount(page, "/sessions/" + IDLE_SESSION);
  const history = page.getByRole("region", { name: "Session history" });
  const row = history.locator('[data-session-anchor="2"]');
  const control = row.getByRole("button", { name: "Read report" });
  await expect(control).toBeVisible();
  const heights = await row.evaluateHandle((row) => {
    const samples: number[] = [];
    const observer = new ResizeObserver(([entry]) => samples.push(entry.borderBoxSize[0].blockSize));
    observer.observe(row);
    return { samples, observer };
  });
  await holdingStill(page, row, async () => {
    await control.click();
    await expect(row.getByRole("button", { name: "Show all", exact: true })).toBeVisible();
    await expect(history).toHaveAttribute("data-layout-settled", "true");
    await frames(page);
    const samples = await heights.evaluate(({ samples, observer }) => {
      observer.disconnect();
      return samples;
    });
    const finalHeight = await row.evaluate((row) => row.getBoundingClientRect().height);
    expect(Math.max(...samples) <= finalHeight + 1).toBeTruthy();
  });
  await capture();
});

for (const [id0, screen, viewportName] of [
  ["desktop", desktop, "desktop"],
  ["phone", mobile, "phone"],
] as const) {
  for (const [id1, colorScheme] of [
    ["light", "light"],
    ["dark", "dark"],
  ] as const) {
    visual(
      "test_expanded_command_stays_collapsible" + "[" + id0 + "-" + id1 + "]",
      { ...screen, colorScheme },
      async (page, capture, viewport) => {
        const colorSuffix = colorScheme === "light" ? "" : `-${colorScheme}`;
        await page.evaluate(() => window.historyLayoutVisual.collapsibleCommandHistory());
        await mount(page, "/sessions/" + IDLE_SESSION);
        await expect(page.locator("html")).toHaveAttribute("data-mantine-color-scheme", colorScheme);
        const history = page.getByRole("region", { name: "Session history", exact: true });
        for (let i = 0; i < 40; i++) {
          await expect(history).toHaveAttribute("data-layout-settled", "true", { timeout: 30000 });
          if ((await history.evaluate((area) => area.scrollTop)) === 0) {
            break;
          }
          await wheel(page, -400);
        }
        await wheel(page, 10000);
        await expect(history).toHaveAttribute("data-layout-settled", "true", { timeout: 30000 });
        const run = history.locator("[data-session-anchor]").filter({ hasText: "3 tool calls" });
        const runCard = run.locator(":scope > .ui-collapsible-card");
        await readAt(page, run, 0.1);
        await run.locator(".ui-disclosure-summary").first().click();
        const [call] = toolCallIn(run, "a");
        await call.locator(".ui-disclosure-summary").first().click();
        const command = call.locator('.ui-clamped-block[data-label="Command"]');
        const output = call.locator('.ui-clamped-block[data-label="Output"]');
        const showAll = command.getByRole("button", { name: "Show all 24 lines", exact: true });
        const collapse = command.getByRole("button", { name: "Command", exact: true });
        await readAt(page, showAll, 0.3);
        const editor = await command.locator(".cm-editor").elementHandle();
        if (!editor) throw new Error("Missing editor");
        for (const repeat of Array.from({ length: 2 }, (_, index) => index)) {
          await selectCommandLine(page, command, "echo command line 0");
          const commandTextBefore = await firstCharacterLeft(command);
          const outputTextBefore = await firstCharacterLeft(output);
          await showAll.click();
          await frames(page);
          await expect(command).toHaveAttribute("data-expanded", "true");
          await expect(command.locator(".ui-clamped-disclosure .ui-disclosure-heading button")).toHaveCount(1);
          expect(await editor.evaluate((node) => node.isConnected)).toBeTruthy();
          expect(await page.evaluate(() => window.getSelection()?.toString())).toEqual("echo command line 0");
          const commandTextAfter = await firstCharacterLeft(command);
          const outputTextAfter = await firstCharacterLeft(output);
          expect(Math.abs(commandTextAfter - commandTextBefore) <= 1).toBeTruthy();
          expect(Math.abs(outputTextAfter - outputTextBefore) <= 1).toBeTruthy();
          const commandHeading = command.locator(".ui-disclosure-heading").first();
          let outputHeading = call.locator(".agentplane-output-disclosure .ui-disclosure-heading").first();
          let callHeading = call.locator(":scope > .ui-disclosure-item > .ui-disclosure-heading");
          const commandLabelLeft = await summaryLabelLeft(commandHeading);
          const outputLabelLeft = await summaryLabelLeft(outputHeading);
          const callLabelLeft = await summaryLabelLeft(callHeading);
          expect(Math.abs(commandTextAfter - commandLabelLeft) <= 1).toBeTruthy();
          expect(Math.abs(outputTextAfter - outputLabelLeft) <= 1).toBeTruthy();
          const commandInset = commandTextAfter - callLabelLeft;
          const outputInset = outputTextAfter - callLabelLeft;
          expect(Math.abs(commandInset - outputInset) <= 1).toBeTruthy();
          await readAt(page, command.locator(".cm-line").filter({ hasText: "echo command line 20" }), 0.5);
          await expect(collapse).toBeInViewport();
          await selectCommandLine(page, command, "echo command line 20");
          if (repeat === 0) {
            await capture({
              label: `Expanded command on ${viewportName} (${colorScheme})`,
              checkpoint: `session-command-expanded-${viewportName}${colorSuffix}`,
            });
          }
          await holdingStill(page, run, async () => {
            await collapse.click();
          });
          await frames(page);
          expect(await editor.evaluate((node) => node.isConnected)).toBeTruthy();
          expect(await page.evaluate(() => window.getSelection()?.toString())).toEqual("echo command line 20");
          await expect(command.locator('[data-clamped="true"]')).toHaveCount(1);
          await expect(showAll).toBeVisible();
          await expect(collapse).toHaveCount(0);
          const runHeading = runCard.locator(":scope > .ui-disclosure > .ui-disclosure-item > .ui-disclosure-heading");
          callHeading = call.locator(":scope > .ui-disclosure-item > .ui-disclosure-heading");
          outputHeading = call.locator(".agentplane-output-disclosure > .ui-disclosure-item > .ui-disclosure-heading");
          const headings = [runHeading, callHeading, outputHeading];
          const headingBoxes = await Promise.all(headings.map((heading) => heading.boundingBox()));
          const frameBox = await runCard.boundingBox();
          expect(headingBoxes.every((box) => box !== null)).toBeTruthy();
          if (!frameBox) throw new Error("Missing frameBox");
          const boxes = headingBoxes.filter((box) => box !== null);
          expect(Math.abs(boxes[0].x - (frameBox.x + 1)) <= 1).toBeTruthy();
          expect(Math.abs(boxes[0].x + boxes[0].width - (frameBox.x + frameBox.width - 1)) <= 1).toBeTruthy();
          const leftEdges = boxes.map((box) => box.x);
          const rightEdges = boxes.map((box) => box.x + box.width);
          expect(Math.max(...leftEdges) - Math.min(...leftEdges) <= 1).toBeTruthy();
          expect(Math.max(...rightEdges) - Math.min(...rightEdges) <= 1).toBeTruthy();
          expect(Math.abs(boxes[1].y - (boxes[0].y + boxes[0].height)) <= 1).toBeTruthy();
          const expectedHeaderHeight = viewport.width < 768 ? 44 : 28;
          expect(
            Math.max(...boxes.map((box) => box.height)) - Math.min(...boxes.map((box) => box.height)) <= 1
          ).toBeTruthy();
          for (const [heading, headingBox] of headings.map((h, i) => [h, boxes[i]] as const)) {
            expect(Math.abs(headingBox.height - expectedHeaderHeight) <= 1).toBeTruthy();
            const labelBox = await heading.locator(".ui-disclosure-summary-content").boundingBox();
            const controlBox = await heading.locator(".ui-disclosure-summary").boundingBox();
            if (!labelBox) throw new Error("Missing labelBox");
            if (!controlBox) throw new Error("Missing controlBox");
            const labelCenter = labelBox.y + labelBox.height / 2;
            const headingCenter = headingBox.y + headingBox.height / 2;
            expect(Math.abs(labelCenter - headingCenter) <= 1).toBeTruthy();
            expect(Math.abs(controlBox.height - headingBox.height) <= 1).toBeTruthy();
            const textBox = await heading.locator(".mantine-Text-root").first().boundingBox();
            if (!textBox) throw new Error("Missing textBox");
            const textCenter = textBox.y + textBox.height / 2;
            expect(Math.abs(textCenter - headingCenter) <= 1).toBeTruthy();
          }
          const previewBox = await callHeading.locator(".transcript-step-preview").boundingBox();
          if (!previewBox) throw new Error("Missing previewBox");
          const callCenter = boxes[1].y + boxes[1].height / 2;
          const previewCenter = previewBox.y + previewBox.height / 2;
          expect(Math.abs(previewCenter - callCenter) <= 1).toBeTruthy();
          const rawRoot = call.locator(".transcript-step-controls .mantine-Switch-root");
          const rawBox = await rawRoot.boundingBox();
          if (!rawBox) throw new Error("Missing rawBox");
          const callRight = boxes[1].x + boxes[1].width;
          expect(callRight - (rawBox.x + rawBox.width) >= 8).toBeTruthy();
          const commandEditor = command.locator(".cm-editor").first();
          await expect(commandEditor).toBeVisible();
          const editorBox = await commandEditor.boundingBox();
          if (!editorBox) throw new Error("Missing editorBox");
          const editorBorders = await commandEditor.evaluate((element) => {
            const style = getComputedStyle(element);
            return [style.borderTopWidth, style.borderRightWidth, style.borderBottomWidth, style.borderLeftWidth];
          });
          expect(editorBorders).toEqual(["0px", "0px", "0px", "0px"]);
          const frameRight = boxes[0].x + boxes[0].width;
          expect(frameRight - (editorBox.x + editorBox.width) >= 8).toBeTruthy();
          const nestedHeadingDisplay = await command.evaluate((block) => {
            const panel = block.querySelector(".ui-clamped-disclosure .ui-disclosure-content");
            if (!panel) throw new Error("clamped disclosure panel is missing");
            const nested = document.createElement("div");
            nested.className = "ui-disclosure";
            const item = document.createElement("div");
            item.className = "ui-disclosure-item";
            const heading = document.createElement("div");
            heading.className = "ui-disclosure-header ui-disclosure-heading";
            item.append(heading);
            nested.append(item);
            panel.append(nested);
            const display = getComputedStyle(heading).display;
            nested.remove();
            return display;
          });
          expect(nestedHeadingDisplay).not.toEqual("none");
          await expect(call.locator(".ui-disclosure-summary").first()).toHaveAttribute("aria-expanded", "true");
          if (repeat === 0) {
            await capture({
              label: `Collapsed command on ${viewportName} (${colorScheme})`,
              checkpoint: `session-command-collapsed-${viewportName}${colorSuffix}`,
            });
          }
        }
      }
    );
  }
}

for (const [id0, following] of [
  ["mid-session", false],
  ["following", true],
] as const) {
  visual(
    "test_opening_a_call_and_its_output_keeps_it_collapsible_while_reading" + "[" + id0 + "]",
    "both",
    async (page, capture, viewport) => {
      await page.evaluate(
        (following) =>
          window.historyLayoutVisual[following ? "collapsibleCommandHistory" : "midSessionCommandHistory"](),
        following
      );
      await mount(page, "/sessions/" + IDLE_SESSION);
      await expect(page.getByRole("region", { name: "Session history", exact: true })).toHaveAttribute(
        "data-layout-settled",
        "true"
      );
      const history = page.getByRole("region", { name: "Session history", exact: true });
      const run = history.locator("[data-session-anchor]").filter({ hasText: "3 tool calls" });
      if (following) {
        await expect(history).toHaveAttribute("data-scroll-mode", "following");
        await page.waitForFunction(() => {
          const area = document.querySelector<HTMLElement>('[aria-label="Session history"]')!;
          return area.scrollHeight - area.clientHeight - area.scrollTop <= 2;
        });
      } else {
        await readAt(page, run, 0.1);
      }
      const summary = run.locator(".ui-disclosure-summary").first();
      await holdingStill(page, run, async () => {
        await summary.click();
        await expect(run.locator(".transcript-step-details")).toHaveCount(3);
      });
      const [call, card] = toolCallIn(run, "a");
      const showAll = call.getByRole("button", { name: "Show all 60 lines" });
      await holdingStill(page, card, async () => {
        await call.locator(".ui-disclosure-summary").first().click();
        await expect(showAll).toBeVisible();
      });
      await capture({ checkpoint: "call-open" });
      await readAt(page, showAll, 0.5);
      const [collapse, outputLine] = await scrollIntoToolOutput(page, call, showAll);
      await expect(collapse).toHaveAttribute("aria-expanded", "true");
      const collapseBox = await collapse.boundingBox();
      const outputHeading = call.locator(".agentplane-output-disclosure .ui-disclosure-heading");
      const outputHeadingBox = await outputHeading.boundingBox();
      const callHeadingBox = await call.locator(".ui-disclosure-heading").first().boundingBox();
      const runHeadingBox = await run.locator(".ui-disclosure-heading").first().boundingBox();
      const historyBox = await history.boundingBox();
      if (!collapseBox) throw new Error("Missing collapseBox");
      if (!outputHeadingBox) throw new Error("Missing outputHeadingBox");
      if (!callHeadingBox) throw new Error("Missing callHeadingBox");
      if (!runHeadingBox) throw new Error("Missing runHeadingBox");
      if (!historyBox) throw new Error("Missing historyBox");
      const minimumControlHeight = viewport === mobile ? 44 : 28;
      expect(collapseBox.height >= minimumControlHeight).toBeTruthy();
      if (viewport.width === desktop.width) {
        for (const [, headingBox] of [
          ["run", runHeadingBox],
          ["tool call", callHeadingBox],
          ["output", outputHeadingBox],
        ] as const) {
          expect(headingBox.height <= 30).toBeTruthy();
        }
      }
      const cardBox = await card.boundingBox();
      if (!cardBox) throw new Error("Missing cardBox");
      expect(outputHeadingBox.x >= cardBox.x - 1).toBeTruthy();
      expect(outputHeadingBox.x + outputHeadingBox.width <= cardBox.x + cardBox.width + 1).toBeTruthy();
      expect(Math.abs(runHeadingBox.y - historyBox.y) <= 2).toBeTruthy();
      expect(Math.abs(callHeadingBox.y - (runHeadingBox.y + runHeadingBox.height)) <= 2).toBeTruthy();
      expect(Math.abs(outputHeadingBox.y - (callHeadingBox.y + callHeadingBox.height)) <= 2).toBeTruthy();
      expect(Math.abs(collapseBox.y - outputHeadingBox.y) <= 2).toBeTruthy();
      const activeStickyAction = await page.evaluate(
        (point) => document.elementFromPoint(point.x, point.y)?.closest("button")?.getAttribute("aria-expanded"),
        { x: collapseBox.x + collapseBox.width / 2, y: collapseBox.y + collapseBox.height / 2 }
      );
      expect(activeStickyAction).toEqual("true");
      const showLess = outputHeading.getByRole("button", { name: "Show less Output" });
      await expect(showLess).toBeInViewport({ ratio: 1 });
      await showLess.click();
      await expect(call.locator('.ui-clamped-block[data-label="Output"]')).toHaveAttribute("data-expanded", "false");
      await expect(outputLine).not.toBeInViewport();
      await expect(showAll).toBeVisible();
      await showAll.click();
      await readAt(page, outputLine, 0.5);
      await expect(collapse).toBeInViewport();
      if (following) {
        await collapse.click();
      } else {
        await holdingStill(page, collapse, async () => {
          await collapse.click();
        });
      }
      await expect(history).toHaveAttribute("data-scroll-mode", "reading");
      await expect(collapse).toHaveAttribute("aria-expanded", "false");
      await expect(outputLine).toBeHidden();
      await expect(call.locator(".ui-disclosure-summary").first()).toHaveAttribute("aria-expanded", "true");
      await expect(run.locator(".ui-disclosure-summary").first()).toHaveAttribute("aria-expanded", "true");
      for (const heading of [
        run.locator(".ui-disclosure-heading").first(),
        call.locator(".ui-disclosure-heading").first(),
        call.locator(".agentplane-output-disclosure .ui-disclosure-heading"),
      ] as const) {
        await expect(heading).toBeInViewport();
      }
      await capture({ checkpoint: "output-collapsed" });
    }
  );
}
