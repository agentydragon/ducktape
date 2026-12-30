import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";

import { visual } from "../../../testing/frontend_visual/visual_page";
import type {} from "./transcript.fixture";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

// The desktop panel is as wide as beside the session list in a 1440px window.
const screens = [
  { name: "desktop", viewport: { width: 1112, height: 1000, scale: 1 } },
  { name: "mobile", viewport: { width: 390, height: 1000, scale: 1 } },
];

const expectSettled = (history: Locator) => expect(history).toHaveAttribute("data-layout-settled", "true");
const rawToggle = (row: Locator) => row.getByRole("button", { name: "Raw JSONL record", exact: true });
const rawPanel = (row: Locator) => row.getByRole("region", { name: "Raw JSONL record" });
const steps = (history: Locator, kind: string) => history.locator(`[data-activity-step="${kind}"]`);

async function openTranscript(page: Page, sessionId: string): Promise<Locator> {
  await page.evaluate((sessionId) => window.transcript.mountTranscript(sessionId), sessionId);
  const history = page.getByRole("region", { name: "Conversation records" });
  await expectSettled(history);
  return history;
}

for (const { name, viewport } of screens) {
  visual(`transcript-disclosures-${name}`, viewport, async (page, capture) => {
    const history = await openTranscript(page, "mixed-transcript-fixture");
    const group = history.getByRole("button", { name: /read_build_log/ });
    const reasoning = history.getByText("I will inspect the build log.", { exact: true });
    await expect(group).toHaveAttribute("aria-expanded", "false");
    await expect(history).toContainText("missing test configuration");
    await expect(reasoning).toBeVisible();
    await capture({ checkpoint: "folded" });

    const user = history.locator('[data-event-ordinal="2"]');
    await expect(rawToggle(user)).toHaveCSS("position", "absolute");
    await expect(rawPanel(user)).toHaveCount(0);
    await user.locator(".transcript-user-bubble").hover();
    await expect(rawToggle(user)).toBeVisible();
    await rawToggle(user).click();
    await rawPanel(user).scrollIntoViewIfNeeded();
    await expect(rawPanel(user)).toContainText("Inspect the archived build failure");
    await rawPanel(user).getByRole("button", { name: "Exact line bytes (base64)" }).click();
    await expect(rawPanel(user).locator("pre")).toHaveCount(1);
    await expectSettled(history);
    await capture({ checkpoint: "raw_inspection" });
    await rawToggle(user).click();
    await expect(rawPanel(user)).toHaveCount(0);

    await group.click();
    await expectSettled(history);
    await expect(group).toHaveAttribute("aria-expanded", "true");
    await expect(reasoning).toBeVisible();
    const tool = steps(history, "tool");
    await expect(tool).toContainText("Fixture build output");
    await tool.scrollIntoViewIfNeeded();
    await expectSettled(history);
    await expect(tool).toBeInViewport();
    await capture({ checkpoint: "expanded" });
    await group.click();
    await expectSettled(history);
    await expect(group).toHaveAttribute("aria-expanded", "false");
  });

  visual(`codex-work-steps-${name}`, viewport, async (page, capture) => {
    const history = await openTranscript(page, "codex-work-fixture");
    await expect(history).toContainText("The components are shared.");
    await expect(history).toContainText("Context compacted");
    await expect(history).not.toContainText("Structured record;");
    await expect(history.locator("[data-activity-step]")).toHaveCount(0);
    await capture({ checkpoint: "collapsed" });

    await history.getByRole("button", { name: "1 tool call, 1 agent message", exact: true }).click();
    await history.getByRole("button", { name: "1 tool call, 2 reasoning steps", exact: true }).click();
    await expect(steps(history, "tool")).toHaveCount(2);
    await expect(steps(history, "reasoning")).toHaveCount(1);
    await expect(steps(history, "subagent")).toContainText("/root/shared_steps");
    await capture({ checkpoint: "steps" });

    const tool = steps(history, "tool").filter({ hasText: "run_checks" });
    const output = tool.getByRole("region", { name: "Output", exact: true });
    const clamped = tool.locator('[data-clamped="true"]');
    await tool.getByRole("button", { name: /run_checks/ }).click();
    await output.scrollIntoViewIfNeeded();
    await expect(tool).toContainText("PASS check 01");
    await expect(clamped).toHaveCount(1);
    await tool.scrollIntoViewIfNeeded();
    await expectSettled(history);
    await capture({ checkpoint: "tool_output" });

    await tool.getByRole("button", { name: "Show all 48 lines", exact: true }).click();
    await expect(clamped).toHaveCount(0);
    // CodeMirror measures only the lines it draws and its estimate for the rest is off for wrapped lines, so
    // the output keeps changing height as scrolling draws them. `data-layout-settled` does not wait for that,
    // and a scroll computed early lands elsewhere than a late one. Draw every line first, then scroll back so
    // the raw records opened next start out of view.
    await output.evaluate((element) => element.scrollIntoView({ block: "end" }));
    await expect(output).toContainText("PASS check 48");
    await output.evaluate((element) => element.scrollIntoView({ block: "start" }));
    await expectSettled(history);
    await tool.hover();
    await rawToggle(tool).click();
    await expect(rawPanel(tool)).toHaveCount(2);
    await rawPanel(tool).first().scrollIntoViewIfNeeded();
    await expect(tool).toContainText('"call_id": "check"');
    await expectSettled(history);
    await capture({ checkpoint: "source" });
  });

  visual(`claude-attachments-${name}`, viewport, async (page, capture) => {
    const history = await openTranscript(page, "claude-attachments-fixture");
    await history.getByRole("button", { name: "2 attachments", exact: true }).click();
    const attachments = steps(history, "attachment");
    await expect(attachments).toHaveCount(2);
    await expect(history).not.toContainText("Structured record;");
    await expect(history).not.toContainText("export const enabled");
    await capture({ checkpoint: "collapsed" });
    const edited = attachments.filter({ hasText: "edited text file" });
    await edited.getByRole("button", { name: /Attachment · edited text file/ }).click();
    await edited.getByRole("region", { name: "Details", exact: true }).scrollIntoViewIfNeeded();
    await expect(edited).toContainText("export const enabled = true;");
    await expectSettled(history);
    await capture({ checkpoint: "expanded" });
  });

  visual(`claude-paired-steps-${name}`, viewport, async (page, capture) => {
    const history = await openTranscript(page, "claude-work-fixture");
    await expect(history).toContainText("The captured check failed. I'll inspect its configuration.");
    await expect(history).toContainText("Use the captured data only.");
    await capture({ checkpoint: "collapsed" });

    const group = history.getByRole("button", { name: /^2 tool calls, 1 reasoning step, 1 attachment/ });
    await expect(group).toContainText("Failed");
    await group.click();
    const tools = steps(history, "tool");
    await expect(tools).toHaveCount(3);
    const read = tools.filter({ hasText: "README.md" });
    const failed = tools.filter({ hasText: "check-fixture" });
    await expect(read.getByRole("button", { name: /^Read/ })).toHaveAttribute("aria-expanded", "false");
    await capture({ checkpoint: "steps" });

    await read.getByRole("button", { name: /^Read/ }).click();
    await read.getByRole("region", { name: "Output", exact: true }).scrollIntoViewIfNeeded();
    await expect(read).toContainText("The fixture README documents the required setting.");
    await failed.getByRole("button", { name: /^Bash/ }).click();
    await failed.getByRole("region", { name: "Output", exact: true }).scrollIntoViewIfNeeded();
    await expect(failed).toContainText("The captured test could not find the required setting.");
    await expectSettled(history);
    await capture({ checkpoint: "tool_results" });

    await failed.hover();
    await rawToggle(failed).click();
    await expect(rawPanel(failed)).toHaveCount(2);
    await rawPanel(failed).last().scrollIntoViewIfNeeded();
    await expect(failed).toContainText('"tool_use_id": "run-check"');
    await expectSettled(history);
    await capture({ checkpoint: "sources" });
  });
}
