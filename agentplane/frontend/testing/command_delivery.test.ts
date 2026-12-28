import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { it, vi } from "vitest";
import { run, variants, waitForStable } from "./visual_page";
import type { HistoryControls } from "./visual_entry";

declare global {
  interface Window {
    historyControls: HistoryControls;
  }
}
vi.setConfig({ testTimeout: 60000 });

function command(page: Page, id: string) {
  return page.locator(`[data-command-id="${id}"]`);
}

async function bounds(row: Locator) {
  const box = await row.boundingBox();
  if (!box) throw new Error("Missing bounding box: " + row.toString());
  return box;
}

async function expectCommandLights(row: Locator, states: string[]) {
  const lights = row.locator(".agentplane-command-light");
  await expect(lights).toHaveCount(states.length);
  for (const [index, state] of states.entries()) await expect(lights.nth(index)).toHaveAttribute("data-state", state);
}
async function expectDismissBelowStatus(progress: Locator, dismiss: Locator) {
  const status = await bounds(progress);
  const button = await bounds(dismiss);
  expect(button.y).toBeGreaterThanOrEqual(status.y + status.height);
  expect(Math.abs(button.x + button.width - status.x - status.width)).toBeLessThanOrEqual(1);
}
async function expectDeliveryGutter(row: Locator) {
  const bubble = await bounds(row.locator(".transcript-user-bubble"));
  const aside = row.locator(".transcript-user-message-aside");
  const progress = aside.locator(".agentplane-command-progress-inline");
  const dismiss = aside.getByRole("button", { name: "Dismiss delivery issue" });
  expect((await bounds(aside)).y).toBeLessThan(bubble.y + bubble.height);
  for (const el of [progress, progress.locator(".agentplane-command-lights"), dismiss]) {
    await expect(el).toBeVisible();
    const box = await bounds(el);
    expect(box.width).toBeGreaterThan(0);
    expect(box.x + box.width).toBeLessThanOrEqual(bubble.x);
  }
  await expectDismissBelowStatus(progress, dismiss);
}
async function openHistory(page: Page) {
  await page.getByRole("button", { name: "More", exact: true }).click();
  await page.getByRole("menuitem", { name: "Delivery history", exact: true }).click();
  return page.getByRole("dialog", { name: "Delivery history" });
}

it.each(variants("test_command_progress_semantics", true))("$id", async ({ id, viewport }) => {
  await run(id, viewport, async (page, capture) => {
    await page.evaluate(() => {
      const h = window.historyControls;
      h.commandProgress();
      h.mountSession("running");
    });
    await waitForStable(page);
    const inputRow = command(page, "progress-input");
    await expect(inputRow.locator('[data-stage="admitted"]')).toBeVisible();
    await expect(inputRow.locator(".agentplane-command-light")).toHaveCount(4);
    const detail = inputRow.getByRole("tooltip");
    await expect(detail).toBeHidden();
    const modelRow = command(page, "progress-model");
    await expect(modelRow).toContainText("test-model-next");
    await expect(modelRow.locator(".transcript-user-message-aside .agentplane-command-progress")).toBeVisible();
    for (const commandId of ["progress-noop", "progress-noop-input"]) {
      const noOp = command(page, commandId);
      await expect(noOp.getByText("No-op")).toBeVisible();
      await expect(noOp.locator(".agentplane-command-progress")).toHaveCount(0);
    }
    await inputRow.scrollIntoViewIfNeeded();
    await waitForStable(page);
    const failedInput = command(page, "progress-failed-input");
    const appliedInput = command(page, "progress-applied-input");
    await expect(failedInput.getByRole("alert")).toHaveText("Execution failed");
    await expect(appliedInput.locator('[data-stage="effected"]')).toBeAttached();
    await failedInput.scrollIntoViewIfNeeded();
    await waitForStable(page);
    const bubbleSelector = ".transcript-user-bubble";
    const pendingBox = await bounds(inputRow.locator(bubbleSelector));
    await expectDismissBelowStatus(
      failedInput.getByRole("alert"),
      failedInput.getByRole("button", { name: "Dismiss execution failure" })
    );
    for (const row of [failedInput, appliedInput]) {
      const box = await bounds(row.locator(bubbleSelector));
      expect(Math.abs(box.width - pendingBox.width)).toBeLessThanOrEqual(1);
      expect(Math.abs(box.x - pendingBox.x)).toBeLessThanOrEqual(1);
    }
    await page.mouse.move(0, 0);
    await capture({ checkpoint: "input_bubble_widths" });
    const effected = command(page, "progress-effected");
    await expect(effected).toContainText("applied-model");
    await expect(effected.locator(".agentplane-command-check")).toHaveCount(1);
    const history = page.getByRole("region", { name: "Session history" });
    for (const row of [modelRow, effected]) {
      expect(await row.evaluate((node) => !!node.closest('[aria-label="Session history"]'))).toBe(true);
    }
    const anchor = (row: Locator) =>
      row.evaluate((node) => Number(node.closest("[data-thread-anchor]")?.getAttribute("data-thread-anchor")));
    expect(await anchor(modelRow)).toBeLessThan(await anchor(effected));
    await modelRow.scrollIntoViewIfNeeded();
    await capture({ target: history, checkpoint: "controls" });
    const inputIndicator = inputRow.locator(".agentplane-command-progress-hit");
    if (viewport.hasTouch) {
      await inputIndicator.tap();
      await expect(inputRow.locator('[data-touch-open="true"]')).toBeVisible();
    } else {
      await inputIndicator.hover();
    }
    await expect(detail).toBeVisible();
    await expect(detail).toBeInViewport({ ratio: 1 });
    await capture({ checkpoint: "detail" });
    const effortRow = command(page, "progress-effort");
    const effortFailure = effortRow.getByRole("alert");
    await expect(effortFailure).toHaveText("Execution failed");
    await expectCommandLights(effortRow, ["done", "done", "done", "failed"]);
    await effortRow.scrollIntoViewIfNeeded();
    await expect(effortFailure).toBeInViewport({ ratio: 1 });
    const effortDetails = effortRow.getByRole("button", { name: "Execution failed · delivery details" });
    if (viewport.hasTouch) {
      await effortDetails.tap();
      // Chromium briefly paints a tap highlight before applying the hover underline.
      await expect(effortDetails).toHaveCSS("text-decoration-style", "solid");
    } else {
      await effortDetails.press("Enter");
    }
    await expect(page.getByRole("dialog", { name: "Delivery details" })).toContainText("Not supported by harness");
    await capture({ checkpoint: "effort_detail" });
    await effortDetails.click();
    await expect(page.getByRole("dialog", { name: "Delivery details" })).toHaveCount(0);
    const dismiss = effortRow.getByRole("button", { name: "Dismiss execution failure" });
    await expectDismissBelowStatus(effortFailure, dismiss);
    await dismiss.click();
    await expect(effortRow).toHaveCount(0);
    await failedInput.getByRole("button", { name: "Dismiss execution failure" }).click();
    await expect(failedInput).toHaveCount(0);
    await page.mouse.move(0, 0);
    const noopInput = command(page, "progress-noop-input");
    await noopInput.getByRole("button", { name: "Dismiss no-op" }).click();
    await expect(noopInput).toHaveCount(0);
    await capture({ checkpoint: "execution_failures_dismissed" });
    const archive = await openHistory(page);
    await archive.getByRole("tab", { name: "Dismissed outcomes" }).click();
    await expect(archive).toContainText("Nothing to do");
    await expect(archive).toContainText("Not supported by harness");
    await expect(archive).toContainText("The harness stopped before processing the message.");
    await page.mouse.move(0, 0);
    await capture({ target: archive, checkpoint: "dismissed_execution_failures_archive" });
    await page.keyboard.press("Escape");
    await expect(archive).toHaveCount(0);
    const inputHit = appliedInput.locator(".agentplane-command-progress-hit");
    await expect(appliedInput.locator(".agentplane-command-light")).toHaveCount(0);
    await expect(inputHit).toHaveCSS("opacity", "0");
    if (viewport.hasTouch) {
      await appliedInput.locator(".transcript-user-bubble").tap();
    } else {
      await appliedInput.locator(".transcript-user-bubble").hover();
    }
    await expect(inputHit).toHaveCSS("opacity", "1");
    await capture({ target: appliedInput, checkpoint: "applied_input" });
  });
});

it.each(variants("test_dispatcher_queued_while_sandbox_wakes"))("$id", async ({ id, viewport }) => {
  await run(id, viewport, async (page, capture) => {
    await page.evaluate(async () => {
      const h = window.historyControls;
      h.pendingCommands();
      h.enableSuspendedSandboxWakeOnMessage();
      await h.rememberDispatch(true);
      h.mountSession("suspended");
    });
    await waitForStable(page);
    await expect(page.getByRole("textbox", { name: "Message" })).toBeEnabled();
    await expect(page.getByRole("textbox", { name: "Message" })).toHaveAttribute(
      "placeholder",
      "Environment is suspended (on request). Wake on message is on; submitted commands will queue while it wakes. Enter sends, Shift+Enter or Ctrl+Enter for a new line"
    );
    await expect(page.getByText("Environment is suspended")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Resume Environment" })).toHaveCount(0);
    const row = command(page, "queued-dispatch");
    await expect(row).toContainText("Environment is waking; message is queued");
    await expect(row.locator('[data-stage="queued"]')).toBeVisible();
    await expect(row.locator(".agentplane-command-light")).toHaveCount(4);
    await expect(row.getByRole("button", { name: "Retry" })).toHaveCount(0);
    await expect(row.getByRole("button", { name: "Cancel" })).toHaveCount(0);
    await capture({ checkpoint: "wake_composer_placeholder" });
    await page.getByRole("textbox", { name: "Message" }).fill("Please wake the Environment and continue.");
    await expect(page.getByRole("button", { name: "Send" })).toBeEnabled();
    await capture();
  });
});

it.each(variants("test_dispatch_watch_interruption_and_recovery"))("$id", async ({ id, viewport }) => {
  await run(id, viewport, async (page, capture) => {
    await page.evaluate(async () => {
      const h = window.historyControls;
      await h.rememberDispatch();
      h.setWatchUnavailable(true);
      h.ageOutage(6000);
      h.mountSession("running");
    });
    const queued = command(page, "queued-dispatch").locator('[data-stage="queued"]');
    const kept = page.locator('.agentplane-last-seen[data-stale="true"]').filter({ has: queued });
    await expect(kept.locator(".agentplane-last-seen-label")).toHaveText("Last seen");
    await expect(queued).toBeVisible();
    await capture({ checkpoint: "dispatch_watch_disconnected" });
    await page.evaluate(() => window.historyControls.setWatchUnavailable(false));
    await expect(kept).toHaveCount(0, { timeout: 15000 });
    await expect(queued).toBeVisible();
    await capture({ checkpoint: "dispatch_watch_recovered" });
  });
});

it.each(variants("test_dispatcher_notice_acknowledgement"))("$id", async ({ id, viewport }) => {
  await run(id, viewport, async (page, capture) => {
    const ids = await page.evaluate(() => {
      const h = window.historyControls;
      const ids = h.dispatchWorkset(true);
      h.mountSession("running");
      return ids;
    });
    const unknown = command(page, ids.unknown);
    const failure = command(page, ids.failure);
    await expect(unknown).toContainText("Outcome unknown");
    await expect(failure.getByRole("button", { name: "Delivery failed · delivery details" })).toBeVisible();
    const dismiss = unknown.getByRole("button", { name: "Dismiss delivery issue" });
    await dismiss.scrollIntoViewIfNeeded();
    await page.mouse.move(0, 0);
    await capture({ target: unknown, checkpoint: "delivery_issues" });
    await dismiss.click();
    await expect(unknown).toHaveCount(0);
    await expect(failure).toBeVisible();
    await page.mouse.move(0, 0);
    await capture({ target: failure, checkpoint: "delivery_issue_acknowledged" });
    const olderIssues = page.getByRole("button", { name: "Older delivery issues" });
    await olderIssues.focus();
    await olderIssues.press("Enter");
    const history = page.getByRole("dialog", { name: "Delivery history" });
    await expect(history.getByRole("tab", { name: "Retained receipts" })).toHaveAttribute("aria-selected", "true");
    await history.getByRole("tab", { name: "Acknowledged" }).click();
    await expect(history).toContainText("Model change · Outcome unknown");
    await history.getByRole("button", { name: "Show full reason" }).click();
    await expect(history).toContainText("disconnected execution stream.");
    await page.mouse.move(0, 0);
    await capture({ target: history, checkpoint: "delivery_issue_history" });
  });
});

it.each(variants("test_outstanding_command_conversation", true))("$id", async ({ id, viewport }) => {
  await run(id, viewport, async (page, capture) => {
    const ids = await page.evaluate(() => {
      const h = window.historyControls;
      const ids = h.outstandingCommandConversation();
      h.mountSession("running");
      return ids;
    });
    const history = page.getByRole("region", { name: "Session history" });
    const phase = command(page, ids.phase);
    const continuation = command(page, ids.continuation);
    const model = command(page, ids.model);
    const queued = command(page, ids.queued);
    await expect(history.getByText("The previous deployment is healthy.")).toBeVisible();
    await expect(phase).toHaveCount(1);
    await expect(phase.getByRole("status")).toHaveText("Outcome unknown");
    await expectCommandLights(phase, ["done", "done", "done", "uncertain"]);
    await expect(continuation.getByText("continue", { exact: true })).toBeVisible();
    const modelText = model.locator(".transcript-verbatim");
    await expect(modelText).toHaveText("Set model: chatgpt-sub/oai-responses/gpt-6.2-sol");
    await expect(modelText).toHaveCSS("font-style", "italic");
    await expect(modelText).toHaveCSS("text-align", "right");
    await expect(queued).toContainText("Review the deployment once the Environment is ready.");
    await expect(history.locator('[data-command-id^="ad710000-"]')).toHaveCount(0);
    await expect(page.getByText("More commands in Delivery history")).toHaveCount(0);
    await phase.scrollIntoViewIfNeeded();
    await expectDeliveryGutter(phase);
    await expectDeliveryGutter(continuation);
    await page.mouse.move(0, 0);
    await capture({ checkpoint: "unknown_on_history_input" });
    const collapsed = await bounds(phase);
    const detailsButton = phase.getByRole("button", { name: "Outcome unknown · delivery details" });
    const details = page.getByRole("dialog", { name: "Delivery details" });
    await expect(details).toHaveCount(0);
    if (viewport.hasTouch) {
      await detailsButton.tap();
    } else {
      await detailsButton.focus();
      await detailsButton.press("Enter");
    }
    await expect(details).toContainText("Dispatcher did not receive an outcome before the runner disconnected.");
    await expect(details).toContainText("Runner accepted the command");
    const expanded = await bounds(phase);
    expect(Math.abs(expanded.height - collapsed.height)).toBeLessThanOrEqual(1);
    await page.mouse.move(0, 0);
    await capture({ checkpoint: "unknown_on_history_input_details" });
    if (viewport.hasTouch) {
      await detailsButton.tap();
    } else {
      await page.keyboard.press("Escape");
      await expect(detailsButton).toBeFocused();
    }
    await expect(details).toHaveCount(0);
    await phase.getByRole("button", { name: "Dismiss delivery issue" }).click();
    await expect(phase).toHaveCount(1);
    await expect(phase.locator(".transcript-user-message-aside")).toHaveCount(0);
    await expect(phase.getByText("Save a deployment summary.", { exact: true })).toBeVisible();
    await page.mouse.move(0, 0);
    await capture({ checkpoint: "history_input_after_dismissal" });
    await model.scrollIntoViewIfNeeded();
    await expect(model.locator(".transcript-user-bubble")).toHaveCSS("background-color", "rgba(0, 0, 0, 0)");
    await expectDeliveryGutter(model);
    const modelStatus = model.getByRole("status");
    await expect(modelStatus).toHaveText("Outcome unknown");
    await expect(modelStatus).toHaveAccessibleName("Outcome unknown · latest delivery attempt returned an error");
    await expect(model.getByRole("alert")).toHaveCount(0);
    await expectCommandLights(model, ["done", "failed", "future", "future"]);
    await page.mouse.move(0, 0);
    await capture({ checkpoint: "outstanding_controls_and_new_input" });
    const modelCollapsed = await bounds(model);
    const modelDetails = model.getByRole("button", { name: "Outcome unknown · delivery details" });
    if (viewport.hasTouch) {
      await modelDetails.tap();
    } else {
      const composer = page.getByRole("textbox", { name: "Message" });
      await composer.focus();
      await modelDetails.hover();
      await expect(details).toContainText("the current model configuration is no longer available");
      await expect(composer).toBeFocused();
      await details.hover();
      // Keep the pointer inside the dialog past its exit grace period.
      await page.waitForTimeout(300);
      await expect(details).toBeVisible();
      await page.mouse.move(0, 0);
      await expect(details).toHaveCount(0);
      await modelDetails.click();
    }
    await expect(details).toContainText("the current model configuration is no longer available");
    const modelExpanded = await bounds(model);
    expect(Math.abs(modelExpanded.height - modelCollapsed.height)).toBeLessThanOrEqual(1);
    await page.mouse.move(0, 0);
    await capture({ checkpoint: "outstanding_control_details" });
    if (viewport.hasTouch) {
      await modelDetails.tap();
    } else {
      await page.keyboard.press("Escape");
      await expect(modelDetails).toBeFocused();
      await modelDetails.press("Space");
      await expect(details).toBeVisible();
      await page.keyboard.press("Escape");
    }
    await expect(details).toHaveCount(0);
    await model.getByRole("button", { name: "Dismiss delivery issue" }).click();
    await expect(model).toHaveCount(0);
    await expect(queued).toBeVisible();
    await page.mouse.move(0, 0);
    await capture({ checkpoint: "outstanding_controls_after_dismissal" });
    const archive = await openHistory(page);
    await expect(archive.getByText("Review the deployment once the Environment is ready.")).toBeVisible();
    const label = archive.getByText("Change model to chatgpt-sub/oai-responses/gpt-6-astra · Outcome unknown", {
      exact: true,
    });
    await expect(label).toBeVisible();
    await page.mouse.move(0, 0);
    const scrollbar = archive.locator('[data-mantine-scrollbar][data-state="visible"]');
    await expect(scrollbar).toBeHidden();
    await capture({ target: archive, checkpoint: "delivery_history_with_original_excerpts" });
    const queuedReceipt = archive.locator(`[data-receipt-id="${ids.queued}"]`);
    await queuedReceipt.getByRole("button", { name: "Show original command" }).click();
    await expect(archive.getByText("Include build status and the last deployment result in the report.")).toBeVisible();
  });
});

it.each(variants("test_acknowledge_saved_issue_outside_workset"))("$id", async ({ id, viewport }) => {
  await run(id, viewport, async (page, capture) => {
    const saved = await page.evaluate(async () => {
      const h = window.historyControls;
      const id = await h.savedDeliveryIssueOutsideWorkset();
      h.mountSession("running");
      return id;
    });
    const local = command(page, saved);
    await expect(local).toContainText("Please keep the original text.");
    const acknowledge = local.getByRole("button", { name: "Dismiss delivery issue" });
    await expect(acknowledge).toBeVisible();
    await local.scrollIntoViewIfNeeded();
    await expectDeliveryGutter(local);
    await page.mouse.move(0, 0);
    await capture({ target: local, checkpoint: "saved_delivery_issue" });
    await acknowledge.click();
    await expect(local).toHaveCount(0);
    const history = await openHistory(page);
    await history.getByRole("tab", { name: "Acknowledged" }).click();
    await expect(history).toContainText("Dispatcher could not deliver the saved input.");
    await page.mouse.move(0, 0);
    await capture({ target: history, checkpoint: "acknowledged_saved_issue" });
  });
});

it.each(variants("test_dispatcher_reports_failed_and_unknown_outcomes_inline", true))(
  "$id",
  async ({ id, viewport }) => {
    await run(id, viewport, async (page, capture) => {
      await page.evaluate(async () => {
        const h = window.historyControls;
        h.pendingCommands();
        await h.rememberFailedAndUnknownDispatches();
        h.mountSession("running");
      });
      await waitForStable(page);
      const row = command(page, "wake-deadline-dispatch");
      const failure = row.getByRole("alert");
      await expect(failure).toBeVisible();
      await expect(failure).toHaveText("Delivery failed");
      await expectCommandLights(row, ["done", "failed", "future", "future"]);
      const unknown = command(page, "unknown-dispatch");
      const status = unknown.getByRole("status");
      await expect(status).toHaveText("Outcome unknown");
      await expectCommandLights(unknown, ["done", "uncertain", "future", "future"]);
      await row.scrollIntoViewIfNeeded();
      await capture({ checkpoint: "delivery_failure_and_unknown" });
      await failure.getByRole("button", { name: "Delivery failed · delivery details" }).click();
      const details = page.getByRole("dialog", { name: "Delivery details" });
      await expect(details).toContainText("Environment did not become Ready within 10 minutes");
      await expect(details).toContainText("Unschedulable: 0/2 nodes are available: PVC is not bound");
      await row.scrollIntoViewIfNeeded();
      await expect(failure).toBeInViewport({ ratio: 1 });
      await capture({ checkpoint: "failed" });
      await page.keyboard.press("Escape");
      await expect(details).toHaveCount(0);
      await expect(unknown.getByRole("alert")).toHaveCount(0);
      await status.getByRole("button", { name: "Outcome unknown · delivery details" }).click();
      await expect(details).toContainText("Connection to the runner closed before it returned a receipt");
      await expect(status).toBeVisible();
      await unknown.scrollIntoViewIfNeeded();
      await expect(status).toBeInViewport({ ratio: 1 });
      await capture();
      await page.keyboard.press("Escape");
      await expect(details).toHaveCount(0);
      const refused = command(page, "runner-refused-dispatch");
      const refusal = refused.getByRole("alert");
      await expect(refusal).toHaveText("Runner refused");
      await expectCommandLights(refused, ["done", "done", "failed", "future"]);
      await refusal.getByRole("button", { name: "Runner refused · delivery details" }).click();
      await expect(details).toContainText("runner FailedPrecondition: session is blocked");
      await refused.scrollIntoViewIfNeeded();
      await expect(refusal).toBeInViewport({ ratio: 1 });
      await capture({ checkpoint: "runner_refused" });
    });
  }
);

it.each(variants("test_detail_of_a_short_message_stays_on_the_page", true))("$id", async ({ id, viewport }) => {
  await run(id, viewport, async (page, capture) => {
    await page.evaluate(async () => {
      const h = window.historyControls;
      h.pendingCommands();
      await h.rememberShortRefusedWake();
      h.mountSession("running");
    });
    await waitForStable(page);
    const row = command(page, "short-wake-refused");
    const indicator = row.locator(".agentplane-command-progress-hit");
    if (viewport.hasTouch) {
      await indicator.tap();
    } else {
      await indicator.hover();
    }
    const tooltip = row.getByRole("tooltip");
    await expect(tooltip).toBeVisible();
    await expect(tooltip).toContainText("could not wake the Environment");
    await expect(tooltip).toBeInViewport({ ratio: 1 });
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)
    ).toBe(true);
    await capture();
  });
});

it.each(variants("test_cancel_unsent_input", true))("$id", async ({ id, viewport }) => {
  await run(id, viewport, async (page, capture) => {
    await page.evaluate(async () => {
      const h = window.historyControls;
      Object.defineProperty(navigator, "onLine", { configurable: true, get: () => false });
      await h.rememberPendingInput();
      h.mountSession("running");
    });
    await waitForStable(page);
    const row = command(page, "locally-retained");
    await expect(row.getByRole("button", { name: "Cancel" })).toBeVisible();
    await expect(row.locator('[data-stage="local"]')).toHaveAttribute(
      "aria-label",
      "Saved in browser · waiting for connection to send"
    );
    await capture({ target: row });
    await row.getByRole("button", { name: "Cancel" }).click();
    await expect(row).toHaveCount(0);
  });
});
