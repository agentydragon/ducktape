import { expect } from "playwright/test";
import type { Locator, Page } from "playwright";
import { vi } from "vitest";
import { desktop, mobile, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type { mountShellCall } from "./shell_calls_entry";

vi.setConfig({ testTimeout: 30000 });
declare global {
  interface Window {
    mountShellCall: typeof mountShellCall;
  }
}

async function focus(target: Locator) {
  await target.evaluate((el) => el.scrollIntoView({ block: "center", inline: "nearest" }));
  await waitForStable(target.page());
  await expect(target).toBeVisible();
  await expect(target).toBeInViewport({ ratio: 1 });
}

async function openCall(page: Page, step: Parameters<typeof mountShellCall>[0][number]) {
  await page.evaluate((step) => window.mountShellCall([step]), step);
  const call = page.locator(".transcript-step-details").first();
  await expect(call).toBeVisible();
  const control = call.locator(".ui-disclosure-summary").first();
  await control.click();
  await expect(control).toHaveAttribute("aria-expanded", "true");
  await expect(call.locator('[aria-busy="true"]')).toHaveCount(0);
  await waitForStable(page);
  return call;
}

visual("test_shell_call_run_previews", "both", async (page, capture) => {
  await page.evaluate(() =>
    window.mountShellCall(["containerList", "reasoning", "holdings", "failedScript", "streaming"])
  );
  await page
    .locator(".ui-disclosure-summary[aria-expanded='false']")
    .filter({ hasText: /tool call/i })
    .first()
    .click();
  await expect(page.locator(".transcript-step-details .transcript-step-preview").first()).toBeVisible();
  await expect(page.locator(".transcript-step-details [aria-busy='true']")).toHaveCount(0);
  const step = page
    .locator(".transcript-steps .transcript-step-details .ui-disclosure-summary[aria-expanded='false']")
    .first();
  await expect(step).toHaveCSS("min-height", "24px");
  await expect(step.locator(".ui-disclosure-summary-content")).toHaveCSS("padding-block-start", "0px");
  await focus(step);
  await capture({ target: page.getByTestId("history-row-frame") });
});
for (const [screen, size] of Object.entries({ desktop, mobile })) {
  for (const [text, tool, step] of [
    ["List every container and its status", "Bash", "containerList"],
    ["Test Bank", "Shell", "holdings"],
  ] as const) {
    visual(
      `test_shell_call_command_and_output[${text.toLowerCase()}-${tool.toLowerCase()}-${screen}]`,
      size,
      async (page, capture) => {
        const call = await openCall(page, step);
        await expect(call).toContainText(text);
        await expect(call.locator(".transcript-step-title")).toHaveText(tool);
        await focus(call.locator(".ui-clamped-block[data-label='Command']"));
        await expect(call.locator(".agentplane-output-label")).toBeVisible();
        await expect(call.locator(".agentplane-output-label")).toBeInViewport({ ratio: 1 });
        await capture({ target: page.getByTestId("history-row-frame") });
      }
    );
  }
}
visual("test_shell_call_raw_arguments_and_json_output", "both", async (page, capture) => {
  const call = await openCall(page, "holdings");
  await expect(call.locator(".transcript-step-title")).toHaveText("Shell");
  const controls = call.locator(".transcript-step-controls");
  await focus(controls);
  await call.locator("label").filter({ hasText: /^Raw$/ }).click();
  await expect(call.getByRole("switch", { name: "Show raw arguments and output" })).toBeChecked();
  const args = call.locator(".ui-clamped-block[data-label='Arguments']");
  await expect(args).toBeVisible();
  await expect(call.locator(".ui-clamped-block[data-label='Command']")).toHaveCount(0);
  await expect(call.locator(".agentplane-output-disclosure .ui-code-block")).toContainText('"institution_name"');
  await focus(args);
  await expect(controls).toBeInViewport({ ratio: 1 });
  await expect(call.locator(".agentplane-output-label")).toBeInViewport({ ratio: 1 });
  await capture({ target: page.getByTestId("history-row-frame"), clearHover: true });
});
visual("test_expanded_command_uses_heading_to_collapse", "both", async (page, capture, viewport) => {
  const call = await openCall(page, viewport.width === mobile.width ? "holdings" : "failedScript");
  const command = call.locator(".ui-clamped-block[data-label='Command']");
  await command
    .getByRole("button", { name: /^Show all/ })
    .first()
    .click();
  const heading = call
    .locator(
      ".ui-clamped-block[data-label='Command'][data-expanded='true'] .ui-clamped-disclosure .ui-disclosure-heading"
    )
    .first();
  await expect(heading.locator("button")).toHaveCount(1);
  await expect(heading.getByRole("button", { name: "Command", expanded: true })).toBeVisible();
  await focus(heading);
  await capture({ target: page.getByTestId("history-row-frame") });
});
