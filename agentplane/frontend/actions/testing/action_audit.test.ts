import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { desktop, mobile, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./action_audit_controls";

declare global {
  interface Window {
    audit: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

async function actions(page: Page, ...flags: Parameters<(typeof Controls)["setFlag"]>[0][]) {
  if (!flags.length) flags.push("pendingActions");
  await page.evaluate((flags) => {
    const a = window.audit;
    for (const flag of flags) a.setFlag(flag);
    if (flags.includes("actionsWaiting")) a.ageOutage(6000);
    a.mountApp("/actions");
  }, flags);
  await expect(page.locator("#app > *").first()).toBeAttached();
}

async function inViewport(target: Locator) {
  await expect(target).toBeVisible();
  await expect(target).toBeInViewport({ ratio: 1 });
}
async function focus(page: Page, target: Locator) {
  await target.evaluate((el) => el.scrollIntoView({ block: "center", inline: "nearest" }));
  await waitForStable(page);
  await inViewport(target);
}
async function receipts(page: Page) {
  const buttons = page.getByRole("button", { name: "Receipt details", exact: true });
  await expect(buttons.first()).toBeAttached();
  for (const button of await buttons.all())
    if ((await button.getAttribute("aria-expanded")) === "false") await button.click();
  await page.mouse.move(0, 0);
}

visual("test_pending_actions_waiting", mobile, async (page, capture) => {
  await actions(page, "actionsWaiting");
  await expect(page.getByRole("status", { name: "Waiting for Actions" })).toBeVisible();
  await expect(page.getByText(/^Waiting for Actions · \d+ s$/)).toBeVisible();
  await expect(page.getByText("End of action history.", { exact: true })).toBeVisible();
  await expect(page.getByRole("status", { name: "Waiting for Action renderers", exact: true })).toHaveCount(0);
  await capture({ target: page.locator("#app") });
});

visual("test_action_history_summaries", "both", async (page, capture) => {
  await actions(page);
  const card = page.locator('[data-action-receipt="70000000-0000-4000-8000-000000000002"]');
  await expect(card.getByRole("button", { name: "Receipt details", exact: true })).toHaveAttribute(
    "aria-expanded",
    "false"
  );
  await expect(page.getByRole("link", { name: "View details for render the test diagram" })).toBeVisible();
  await focus(page, page.getByText("render the test diagram", { exact: true }));
  await capture({ target: page.locator("#app") });
});

for (const kind of ["diagram", "receipt"]) {
  visual("test_action_history_" + kind, "both", async (page, capture) => {
    await actions(page);
    await receipts(page);
    await expect(page.locator(".ui-disclosure-summary").first()).toBeAttached();
    const image = page.locator('img[src^="data:image/"]').first();
    await expect(image).toBeAttached();
    // Mount every lazy editor once so the scroll path doesn't change the receipt positions.
    for (const placeholder of await page.locator(".ui-code-block-placeholder").elementHandles()) {
      await placeholder.evaluate((el) => {
        if (el instanceof Element) el.scrollIntoView({ block: "center" });
      });
      await page.waitForFunction(
        (el) => !el.isConnected || !(el instanceof Element) || !el.classList.contains("ui-code-block-placeholder"),
        placeholder
      );
      await waitForStable(page);
    }
    await focus(page, kind === "diagram" ? image : page.getByText("list the test backup archive", { exact: true }));
    await inViewport(page.getByText(kind === "diagram" ? "render the test diagram" : "History", { exact: true }));
    await capture({ target: page.locator("#app") });
  });
}

visual("test_gmail_draft_history_keeps_request_and_result_together", "both", async (page, capture) => {
  await actions(page, "gmailDraftHistory");
  const card = page.locator('[data-action-receipt="70000000-0000-4000-8000-000000000010"]');
  const overview = card.locator(".agentplane-action-history-compact-overview");
  await expect(overview).toBeVisible();
  await expect(overview.getByText("The release is ready.")).toHaveCount(0);
  await expect(card.getByRole("button", { name: "Receipt details", exact: true })).toHaveAttribute(
    "aria-expanded",
    "false"
  );
  await inViewport(card);
  await capture({ target: card, checkpoint: "compact" });
  await receipts(page);
  await expect(page.getByText("prepare the release email", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Release notes", exact: true })).toBeVisible();
  await expect(page.getByText("Please review it before sending.", { exact: true })).toBeVisible();
  await expect(card.locator('a[href="https://mail.google.com/mail/u/0/#all/release-thread-123"]')).toBeVisible();
  await expect(page.getByText("Result", { exact: true })).toHaveCount(0);
  await capture({ target: page.locator("#app") });
});

for (const kind of ["actions_raw_switches", "action_history_raw_receipt"]) {
  visual("test_" + kind, desktop, async (page, capture) => {
    await actions(page);
    const switches = page.locator("label").filter({ hasText: /^Raw$/ });
    await expect(switches.first()).toBeVisible();
    for (const control of await switches.all()) await control.click();
    await expect(page.locator('input[type="checkbox"]:checked').first()).toBeAttached();
    await focus(
      page,
      kind === "actions_raw_switches" ? switches.last() : page.getByText("Result", { exact: true }).first()
    );
    await capture({ target: page.locator("#app") });
  });
}

visual("test_action_history_automatic_paging", "both", async (page, capture) => {
  await actions(page, "pagedActionHistory", "pendingActions");
  await expect(page.getByTestId("action-history-sentinel")).toBeAttached();
  await page.locator(".agentplane-shell-main").evaluate((el) => {
    el.scrollTop = el.scrollHeight;
  });
  const end = page.getByText("End of action history.", { exact: true });
  await expect(end).toBeAttached();
  const last = page.locator("[data-action-receipt]").last();
  await last.scrollIntoViewIfNeeded();
  await waitForStable(page);
  const result = last.getByTestId("action-execution-outcome").locator(".agentplane-operation-section");
  await expect(result).toHaveCount(1);
  await result.scrollIntoViewIfNeeded();
  await expect(result.locator(".ui-code-block-placeholder")).toHaveCount(0);
  await expect(result.locator(".ui-code-block-container .cm-editor")).toBeVisible();
  await waitForStable(page);
  await focus(page, end);
  await capture({ target: page.locator("#app") });
});

visual("test_action_history_filter", "both", async (page, capture) => {
  await actions(page);
  const auto = page.getByText("search test-repository for auto_allow", { exact: true });
  const filtered = page.getByText("Not auto-allowed", { exact: true });
  const all = page.getByText("All actions", { exact: true });
  await expect(page.getByRole("radio", { name: "Not auto-allowed", exact: true })).toBeChecked();
  await expect(page.getByText("list the test backup archive", { exact: true })).toBeVisible();
  await expect(auto).toHaveCount(0);
  await focus(page, filtered);
  await capture();
  await all.click();
  await expect(page.getByRole("radio", { name: "All actions", exact: true })).toBeChecked();
  await expect(auto).toBeVisible();
  await focus(page, all);
  await capture({ checkpoint: "all-actions" });
  await filtered.click();
  await expect(auto).toHaveCount(0);
});

visual("test_action_request_audit_details", "both", async (page, capture) => {
  const id = "70000000-0000-4000-8000-000000000009";
  await page.evaluate((id) => {
    window.audit.showActionPreview(
      { group: "github", name: "create_pull_request" },
      {
        owner: "example",
        repo: "docs",
        title: "Document environment launch",
        head: "environment-guide",
        base: "devel",
      },
      null
    );
    window.audit.mountApp("/actions/" + id);
  }, id);
  const toggle = page.getByRole("button", { name: "ready-environment ·" });
  await expect(toggle).toHaveCount(1);
  await expect(toggle.locator("time")).toBeVisible();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  for (const name of ["Approve", "Deny"]) await expect(page.getByRole("button", { name, exact: true })).toBeVisible();
  await toggle.click();
  const body = page.locator(".ui-disclosure-item").filter({ has: toggle }).first().locator(".ui-disclosure-body");
  for (const value of ["Requested by agentplane-visual/ready-environment", id])
    await expect(body.getByText(value, { exact: true })).toBeVisible();
  await focus(page, body);
  await capture({ target: page.locator("#app"), clearHover: true });
});

visual("test_actions_history_groups_unavailable", desktop, async (page, capture) => {
  await actions(page, "actionGroupsUnavailable", "pendingActions");
  await expect(page.locator(".ui-disclosure-summary").first()).toBeAttached();
  await expect(page.locator('[role="alert"]').first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});
visual("test_actions_hidden_codepoints", desktop, async (page, capture) => {
  await page.evaluate(() => window.audit.hiddenCodepoints());
  await actions(page);
  for (const kind of ["bidi", "ignorable", "control"])
    await expect(page.locator(".cm-ui-special-char-" + kind).first()).toBeAttached();
  await capture({ target: page.locator("#app") });
});
