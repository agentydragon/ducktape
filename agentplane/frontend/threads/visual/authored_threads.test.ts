import type {} from "./authored_threads.fixture";
import { expect } from "playwright/test";
import type { Page } from "playwright";
import { vi } from "vitest";
import { appMount, visual, desktop, mobile } from "../../../../testing/frontend_visual/visual_page";
import { IDLE_SESSION } from "../../sessions/testing/session_ids";

vi.setConfig({ testTimeout: 90000 });
const touch = { ...mobile, hasTouch: true };
const mount = appMount((route) => window.authoredThreadsVisual.mountApp(route));
visual("test_thread_title_bar_desktop_and_phone", "both", async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads/demo");
  const title = page.locator(".agentplane-page-title-bar");
  await expect(title.getByRole("textbox", { name: "Thread name" })).toBeVisible();
  await expect(title.getByRole("link", { name: "Inspect Session" })).toBeVisible();
  await capture({ target: page.locator(".agentplane-topbar") });
});

visual("test_marking_a_thread_read_keeps_the_title_in_place", desktop, async (page) => {
  await page.evaluate(() => {
    window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads");
    window.authoredThreadsVisual.holdReadMarks(true);
  });
  await mount(page, "/threads/demo");
  const link = page.locator(".agentplane-page-title-bar").getByRole("link", { name: "Inspect Session" });
  const progress = page.locator(".authored-read-progress");
  await expect(progress).toHaveCount(2);
  const marking = await link.boundingBox();
  await page.evaluate(() => window.authoredThreadsVisual.holdReadMarks(false));
  await expect(progress).toHaveCount(0);
  expect(await link.boundingBox()).toEqual(marking);
});

// The Drafts button is marked until the typed text has synced.
async function expectDraftSynced(page: Page) {
  await expect(page.getByRole("button", { name: "Drafts", exact: true })).toBeVisible();
}
// Opening a Thread marks it read a moment later, which clears its sidebar mark. The mark is also missing before the
// read position loads, so its absence alone does not mean the Thread has been marked read.
async function expectMarkedRead(page: Page) {
  await page.waitForFunction(() => window.authoredThreadsVisual.threadIsRead());
  await expect(
    page
      .getByRole("navigation")
      .getByRole("link", { name: /public-coder/ })
      .getByRole("img", { name: "Unread changes" })
  ).toHaveCount(0);
}
async function expectMatchingComposerControls(page: Page) {
  const sizes = [];
  for (const label of ["Drafts", "Interrupt", "Send"] as const) {
    const button = page.getByRole("button", { name: new RegExp(`^${label}\\b`) });
    const box = await button.boundingBox();
    if (!box) throw new Error("Missing box");
    sizes.push(...[Math.round(box.width), Math.round(box.height)]);
  }
  expect(new Set(sizes).size).toEqual(1);
}
visual("test_authored_inbox_badge", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads");
  const sidebar = page.getByRole("navigation");
  const badge = sidebar.getByRole("button", { name: new RegExp("Open inbox:") });
  await badge.click();
  const drawer = page.getByRole("dialog", { name: new RegExp("Notifications") });
  await expect(drawer.locator(`a[href="#/sessions/${IDLE_SESSION}"]`)).toBeVisible();
  await expect(drawer.getByText("Entries after acknowledgement · 5 not acknowledged")).toBeVisible();
  await page.evaluate(() => window.authoredThreadsVisual.addNotificationEntry());
  await expect(drawer.getByText("Entries after acknowledgement · 6 not acknowledged")).toBeVisible();
  await capture({ checkpoint: "linked-inbox" });
  await page.keyboard.press("Escape");
  await expect(drawer).toBeHidden();
  await expect(page).toHaveURL(new RegExp("/threads$"));
  await expect(badge).toHaveText("6");
  await expect(sidebar.getByRole("img", { name: "Unread changes" })).toBeVisible();
  const row = sidebar.locator(".agentplane-sidebar-list-row").filter({ hasText: "public-coder" });
  await row.locator(".agentplane-session-status-mark").click({ position: { x: 4, y: 5 } });
  await expect(page).toHaveURL(new RegExp("/threads/demo$"));
});

visual("test_authored_unread_and_title", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads");
  const sidebar = page.getByRole("navigation");
  const unread = sidebar.getByRole("img", { name: "Unread changes" });
  await expect(unread).toBeVisible();
  await expect(sidebar.getByRole("img", { name: "Previous session archived" })).toBeVisible();
  await expect(sidebar.getByRole("img", { name: "No confirmed session link" })).toHaveCount(1);
  const starts: number[] = await sidebar
    .locator(".agentplane-sidebar-list-row-name:visible")
    .evaluateAll((rows) => rows.map((row) => row.getBoundingClientRect().left));
  expect(starts.length).toEqual(3);
  expect(new Set(starts).size).toEqual(1);
  const counts = page.locator(".agentplane-session-status-indicator .agentplane-sidebar-list-row-notices");
  await expect(counts).toHaveText(["5", "5"]);
  await expect(counts.first()).toHaveAttribute("aria-label", new RegExp("2 notifications queued"));
  await capture({ target: sidebar, checkpoint: "unread-thread" });
  await sidebar.getByRole("link", { name: new RegExp("public-coder") }).click();
  await expect(unread).toHaveCount(0);
  await expect(counts).toHaveText(["5", "5"]);
  await page.evaluate(() => window.authoredThreadsVisual.addNotificationEntry());
  await expect(counts).toHaveText(["6", "6"]);
  const title = page.getByRole("textbox", { name: "Thread name", exact: true });
  await title.fill("WAL investigation");
  await title.press("Enter");
  await expect(sidebar.getByRole("link", { name: new RegExp("WAL investigation") })).toBeVisible();
  await expect(unread).toHaveCount(0);
  await title.fill("Discard this change");
  await title.press("Escape");
  await expect(title).toHaveValue("WAL investigation");
  await capture({ checkpoint: "named-thread" });
  await page.getByRole("link", { name: "Inspect Session" }).click();
  await expect(page.getByRole("link", { name: "Back to Thread" })).toHaveText("WAL investigation");
  await capture({ target: page.locator(".agentplane-topbar"), checkpoint: "named-thread-inspector" });
});

for (const [id0, attached] of [
  ["standalone", false],
  ["closed-session", true],
] as const) {
  visual("test_authored_close_without_open_session" + "[" + id0 + "]", desktop, async (page) => {
    await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
    await page.evaluate(() => window.authoredThreadsVisual.sessionFlags.set("closedSession"));
    await mount(page, attached ? "/threads/demo" : "/threads/standalone");
    if (attached) {
      await expect(page.getByRole("link", { name: "Inspect Session" })).toBeVisible();
    }
    await page.getByRole("button", { name: "Thread actions" }).click();
    await page.getByRole("menuitem", { name: "Close Thread" }).click();
    await expect(page.getByRole("button", { name: "Reopen Thread", exact: true })).toBeVisible();
    await expect(page.getByRole("dialog")).toHaveCount(0);
  });
}

visual("test_authored_close", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads/demo");
  const sidebar = page.getByRole("navigation");
  const row = sidebar.getByRole("link", { name: new RegExp("public-coder") });
  const editor = page.getByRole("textbox", { name: "Message", exact: true });
  await expect(row).toBeVisible();
  await editor.fill("Still drafting");
  const close = sidebar.getByRole("button", { name: new RegExp("Close Thread: public-coder") });
  await expect(close).toHaveCSS("opacity", "0");
  await expectDraftSynced(page);
  await expectMarkedRead(page);
  await capture({ checkpoint: "thread-row-rest" });
  await row.hover();
  await expect(close).toHaveCSS("opacity", "1");
  await capture({ checkpoint: "thread-row-hover" });
  await close.click();
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page).toHaveURL(/\/threads\/demo$/);
  await page.getByRole("button", { name: "Thread actions" }).click();
  await expect(page.getByRole("menuitem", { name: "Close Thread" })).toBeVisible();
  await capture({ checkpoint: "thread-title-menu" });
  await page.getByRole("menuitem", { name: "Close Thread" }).click();
  const dialog = page.getByRole("dialog", { name: "Close Thread?" });
  await expect(dialog).toBeVisible();
  await capture({ checkpoint: "close-thread" });
  await dialog.getByRole("button", { name: "Close Thread" }).click();
  await expect(row).toHaveCount(0);
  await expect(editor).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Edit", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Edited · v2" })).toBeVisible();
  await sidebar.getByRole("switch", { name: "Show closed" }).check();
  await expect(row).toContainText("Closed");
  await row.hover();
  await capture({ checkpoint: "closed-thread" });
  await sidebar.getByRole("button", { name: "Reopen Thread" }).click();
  await expect(editor).toHaveValue("Still drafting");
  await expect(row).not.toContainText("Closed");
});

visual("test_authored_scroll_older", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await page.evaluate(() => window.authoredThreadsVisual.threadFlags.set("manyThreads"));
  await mount(page, "/threads");
  const times = page.getByRole("navigation").locator("time");
  await expect(times.first()).toBeVisible();
  while (true) {
    const loaded = await times.count();
    if (loaded >= 45) break;
    await times.last().scrollIntoViewIfNeeded();
    await expect(times.nth(loaded)).toBeAttached();
  }
  await expect(page.getByRole("link", { name: new RegExp("discussion-42") })).toHaveCount(2);
  await capture({ checkpoint: "thread-scroll-older" });
});

visual("test_authored_read_retry", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await page.evaluate(() => window.authoredThreadsVisual.threadFlags.set("readPositionOutage"));
  await mount(page, "/threads/demo");
  await page.evaluate((value) => window.authoredThreadsVisual.ageOutage(value), 500);
  const pending = page.getByRole("status", { name: new RegExp("Mark Thread demo read") });
  await expect(pending.first()).toBeVisible();
  await capture({ checkpoint: "thread-read-pending" });
  await page.evaluate(() => window.authoredThreadsVisual.threadFlags.set("readPositionOutage", false));
  await expect(page.getByRole("img", { name: "Unread changes" })).toHaveCount(0);
  await expect(pending).toHaveCount(0);
});

visual("test_authored_read_refusal", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await page.evaluate(() => window.authoredThreadsVisual.threadFlags.set("readPositionDenied"));
  await mount(page, "/threads/demo");
  await expect(page.getByText(new RegExp("Could not mark read:.*denied")).first()).toBeVisible();
  await expect(page.getByRole("img", { name: "Unread changes" })).toBeVisible();
  await capture({ checkpoint: "thread-read-refused" });
});

visual("test_authored_live_reorder", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await page.evaluate((value) => window.authoredThreadsVisual.otherThreadReply(value), "");
  await mount(page, "/threads/demo");
  const rows = page
    .getByRole("navigation")
    .getByRole("tabpanel", { name: "Threads" })
    .locator(".agentplane-sidebar-list-row");
  await expect(rows).toHaveCount(2);
  await expect(rows.first()).toContainText("public-coder");
  const editor = page.getByRole("textbox", { name: "Message", exact: true });
  await editor.fill("Check the checkpoint times too.");
  await page.evaluate((value) => window.authoredThreadsVisual.otherThreadReply(value), "Review complete.");
  await expect(rows.first()).toContainText("Review complete.");
  await expect(rows.first().getByRole("img", { name: "Unread changes" })).toBeVisible();
  await expect(rows.last()).toContainText("public-coder");
  await expect(editor).toHaveValue("Check the checkpoint times too.");
  await expectDraftSynced(page);
  await expectMarkedRead(page);
  await capture({ checkpoint: "live-thread-reorder" });
});

visual("test_authored_sidebar", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await page.evaluate(() => window.authoredThreadsVisual.modelFlags.set("centralSamplerEnabled"));
  // Opening an unread Thread would clear its badge during the capture.
  await page.evaluate(() => window.authoredThreadsVisual.seedReadThread());
  await mount(page, "/");
  const sidebar = page.getByRole("navigation");
  const rows = sidebar.locator(".agentplane-sidebar-list-row");
  const publicCoder = rows.filter({ hasText: "public-coder" });
  await sidebar.getByRole("link", { name: new RegExp("public-coder") }).click();
  await expect(page).toHaveURL(new RegExp("/threads/demo$"));
  await expect(publicCoder).toContainClass("current");
  await expect(sidebar.locator("strong").filter({ hasText: "database restart" })).toBeVisible();
  await expect(publicCoder.locator(".agentplane-session-status-indicator")).toBeVisible();
  await capture({ target: sidebar, checkpoint: "thread-sidebar", clearHover: true });
  await sidebar.getByRole("button", { name: "New thread", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "ready-environment", exact: true }).click();
  const checkbox = page.getByRole("checkbox", { name: "Also create a Thread" });
  await expect(checkbox).toBeChecked();
  await sidebar.getByRole("tab", { name: new RegExp("Sessions · \\d+ running") }).click();
  await capture({ target: sidebar, checkpoint: "session-sidebar" });
  await sidebar.getByRole("button", { name: "New session", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "ready-environment", exact: true }).click();
  await expect(checkbox).not.toBeChecked();
  const idle = rows.filter({ hasText: "Idle session" });
  await idle.click({ position: { x: 3, y: 8 } });
  await expect(page).toHaveURL(new RegExp(`/sessions/${IDLE_SESSION}$`));
  // The URL can change before the sidebar selects Sessions.
  await expect(idle).toContainClass("current");
  await sidebar.getByRole("tab", { name: "Threads" }).click();
  await publicCoder.click({ position: { x: 3, y: 8 } });
  await expect(page).toHaveURL(new RegExp("/threads/demo$"));
  await expect(publicCoder).toContainClass("current");
});

visual("test_authored_launch", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await page.evaluate(() => window.authoredThreadsVisual.modelFlags.set("centralSamplerEnabled"));
  await mount(page, "/environments/ready-environment");
  await page.getByRole("button", { name: "New session", exact: true }).click();
  await page.getByRole("combobox", { name: "Harness", exact: true }).click();
  await page.getByRole("option", { name: "Central sampler" }).click();
  const checkbox = page.getByRole("checkbox", { name: "Also create a Thread" });
  await expect(checkbox).toBeChecked();
  await capture({ target: page.getByRole("group", { name: "New session", exact: true }) });
  await checkbox.uncheck();
  await expect(checkbox).not.toBeChecked();
});

visual("test_authored_direct_thread_inspect", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads/demo");
  await expect(page.locator(".agentplane-page-title-status .agentplane-session-status-indicator")).toBeVisible();
  const inspect = page.getByRole("link", { name: "Inspect Session" });
  await expect(inspect).toHaveAttribute("href", new RegExp(`/sessions/${IDLE_SESSION}$`));
  await expect(page.locator(".agentplane-topbar .agentplane-sidebar-list-row-notices")).toHaveText("5");
  await capture({ target: page.locator(".agentplane-topbar") });
  await inspect.click();
  await expect(page.getByRole("link", { name: "Back to Thread" })).toBeVisible();
});

visual("test_authored_inspector", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/sessions/" + IDLE_SESSION);
  await expect(page.getByRole("link", { name: "Back to Thread" })).toHaveText("demo");
  const direct = page.getByRole("checkbox", { name: "Send directly to Session" });
  const editor = page.getByRole("textbox", { name: "Message" });
  await expect(direct).toBeVisible();
  await expect(page.getByRole("button", { name: "More", exact: true })).toBeVisible();
  await expect(editor).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Send", exact: true })).toHaveCount(0);
  await capture({ checkpoint: "authored-inspector" });
  await direct.check();
  await editor.fill("This message goes directly to the Session.");
  await expect(page.getByRole("button", { name: "Send", exact: true })).toBeEnabled();
  await expectDraftSynced(page);
  await capture({ checkpoint: "authored-direct" });
  await page.getByRole("link", { name: "Back to Thread" }).click();
  await expect(page).toHaveURL(/\/threads\/demo$/);
  await page.getByRole("link", { name: "Inspect Session" }).click();
  await expect(direct).not.toBeChecked();
  await expect(editor).toHaveCount(0);
});

visual("test_authored_messenger", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/");
  const sidebar = page.getByRole("navigation");
  await sidebar.getByRole("tab", { name: "Sessions" }).click();
  await sidebar.getByText("Idle session", { exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`/sessions/${IDLE_SESSION}$`));
  await page.getByRole("link", { name: "Back to Thread" }).click();
  await expect(sidebar.getByRole("tab", { name: "Threads" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("link", { name: "Inspect Session" })).toHaveAttribute(
    "href",
    new RegExp(`/sessions/${IDLE_SESSION}$`)
  );
  await expect(
    page.locator(".agentplane-shell-main-content").getByText("The spike starts", { exact: false })
  ).toBeVisible();
  await expect(page.getByRole("button", { name: "Interrupt" })).toBeDisabled();
  await expect(page.locator("strong").filter({ hasText: "two days" })).toBeVisible();
  await expectMarkedRead(page);
  await capture({ checkpoint: "authored-messenger" });
  await page.getByRole("button", { name: "Edited · v2" }).click();
  await expect(page.getByText("Compare the last day of WAL growth.")).toBeVisible();
  await capture({ checkpoint: "authored-revision" });
  await page.keyboard.press("Escape");
  await page.getByText("Compare the last", { exact: false }).hover();
  await page.getByRole("button", { name: "Edit", exact: true }).click();
  await expect(page.getByLabel("Message", { exact: true })).toHaveValue("Compare the last **two days** of WAL growth.");
  await capture({ checkpoint: "authored-edit" });
  await page.evaluate("location.hash = '/threads'");
  await expect(page.locator(".agentplane-shell-main-content").getByText("public-coder · demo")).toBeVisible();
  await capture({ checkpoint: "authored-index" });
});

visual("test_authored_tap_to_edit", touch, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads/demo");
  const pencil = page.getByRole("button", { name: "Edit", exact: true });
  await expect(pencil).toHaveCSS("opacity", "0");
  await page.getByText("Compare the last", { exact: false }).tap();
  await expect(pencil).toHaveCSS("opacity", "1");
  await capture();
  await pencil.tap();
  await expect(page.getByLabel("Message", { exact: true })).toHaveValue("Compare the last **two days** of WAL growth.");
});

visual("test_authored_running", "both", async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("runningThread"));
  await mount(page, "/threads/demo");
  await expect(page.getByRole("button", { name: "Interrupt" })).toBeEnabled();
  await page.getByLabel("Message", { exact: true }).fill("Can you also compare the checkpoint times?");
  await expect(page.getByRole("button", { name: "Send", exact: true })).toBeEnabled();
  await expectMatchingComposerControls(page);
  await expectDraftSynced(page);
  await expectMarkedRead(page);
  await capture();
});

visual("test_authored_drafts", "both", async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads/demo");
  const editor = page.getByRole("textbox", { name: "Message", exact: true });
  const drafts = page.getByRole("button", { name: new RegExp("^Drafts") });
  const pencil = page.getByRole("img", { name: "Unsent draft" }).first();
  await editor.fill("Which writers were active during the restart?");
  await expect(pencil).toHaveCount(0);
  await drafts.click();
  await page.getByRole("menuitem", { name: "+ New draft" }).click();
  await expect(pencil).toBeVisible();
  await editor.fill("Check the checkpoint times too.");
  await expect(drafts).toHaveAccessibleName("Drafts (1)");
  await drafts.click();
  const saved = page.getByRole("menuitem", { name: new RegExp("Which writers") });
  await expect(saved).toBeVisible();
  await capture();
  await saved.click();
  await mount(page, "/threads/another");
  await expect(editor).toHaveValue("");
  if (await page.getByRole("navigation").isVisible()) {
    await expect(page.getByRole("navigation").getByRole("img", { name: "Unsent draft" })).toBeVisible();
  }
  await editor.fill("A separate investigation");
  await mount(page, "/threads/demo");
  await expect(editor).toHaveValue("Which writers were active during the restart?");
  await page.reload();
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads/another");
  await expect(editor).toHaveValue("A separate investigation");
  await mount(page, "/threads/demo");
  await expect(editor).toHaveValue("Which writers were active during the restart?");
});

visual("test_authored_retry", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads/demo");
  const editor = page.getByRole("textbox", { name: "Message", exact: true });
  await editor.fill("Check the checkpoint times.");
  const send = page.getByRole("button", { name: "Send", exact: true });
  await expect(send).toBeEnabled();
  const ready = await send.boundingBox();
  if (!ready) throw new Error("Missing ready");
  await page.evaluate("Object.defineProperty(navigator, 'onLine', {value: false, configurable: true})");
  await editor.press("Enter");
  await expect(page.getByText("Could not post message", { exact: false })).toBeVisible();
  await expect(page.getByRole("button", { name: new RegExp("Draft sync unavailable") })).toBeVisible();
  await expect(editor).toHaveValue("Check the checkpoint times.");
  await capture();
  await page.evaluate("delete navigator.onLine; window.dispatchEvent(new Event('online'))");
  await page.evaluate((value) => window.authoredThreadsVisual.holdPosts(value), true);
  await editor.press("Enter");
  await expect(editor).toHaveValue("");
  await editor.pressSequentially("Compare them to last week.");
  await expect(send).toBeDisabled();
  const pending = await send.boundingBox();
  if (!pending) throw new Error("Missing pending");
  expect(pending.y).toEqual(ready.y);
  await page.evaluate("location.hash = '/threads'");
  await page.locator(".agentplane-shell-main-content").getByRole("link", { name: "public-coder · demo" }).click();
  await expect(editor).toHaveValue("Compare them to last week.");
  await expect(send).toBeDisabled();
  await page.evaluate((value) => window.authoredThreadsVisual.holdPosts(value), false);
  await expect(send).toBeEnabled();
  const [first, retry] = await page.evaluate(() => window.authoredThreadsVisual.postKeys);
  expect(first).toBeTruthy();
  expect(retry).toEqual(first);
  await expect(editor).toHaveValue("Compare them to last week.");
  await page.evaluate("location.hash = '/threads'");
  await page.locator(".agentplane-shell-main-content").getByRole("link", { name: "public-coder · demo" }).click();
  await expect(editor).toHaveValue("Compare them to last week.");
  await expect(page.getByRole("button", { name: new RegExp("^Drafts") })).toHaveAccessibleName("Drafts");
  await editor.press("Enter");
  await expect(editor).toHaveValue("");
  expect((await page.evaluate(() => window.authoredThreadsVisual.postKeys)).at(-1)!).not.toEqual(first);
});

visual("test_authored_follow", desktop, async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads/demo");
  const history = page.getByRole("region", { name: "Thread messages" });
  const composer = page.getByLabel("Message", { exact: true });
  const draft = Array.from({ length: 32 }, (_, index) => index)
    .map((n) => `Observation ${n}`)
    .join("\n\n");
  await composer.fill(draft);
  await composer.press("Shift+Enter");
  await expect(composer).toHaveValue(draft + "\n");
  await composer.press("Enter");
  await expect(composer).toHaveValue("");
  await expect(history.getByText("Observation 31", { exact: false })).toBeInViewport();
  await expectMarkedRead(page);
  await history.hover();
  await page.mouse.wheel(0, -2000);
  const first = history.getByText("Compare the last", { exact: false });
  await expect(first).toBeInViewport();
  await composer.fill("One more observation");
  await composer.press("Enter");
  await expect(composer).toHaveValue("");
  await expect(first).toBeInViewport();
  await expectDraftSynced(page);
  await capture();
  await history.getByRole("button", { name: "Jump to latest" }).click();
  await expect(history.getByText("One more observation")).toBeInViewport();
});

visual("test_thread_context_menu", "touch", async (page, capture) => {
  await page.evaluate(() => window.authoredThreadsVisual.frontendConfigFlags.set("authoredThreads"));
  await mount(page, "/threads/demo");
  const phone = page.viewportSize()!.width < 560;
  if (phone) await page.getByRole("button", { name: "Toggle navigation" }).click();
  const row = page.getByRole("navigation").getByRole("link", { name: /public-coder/ });
  await expect(row).toBeVisible();
  await expectMarkedRead(page);
  if (phone) {
    const box = (await row.boundingBox())!;
    const touch = { pointerType: "touch", pointerId: 1, isPrimary: true, clientX: box.x + 10, clientY: box.y + 10 };
    await page.clock.install({ time: await page.evaluate(() => Date.now()) });
    await row.dispatchEvent("pointerdown", touch);
    await page.clock.fastForward(600);
    await row.dispatchEvent("pointerup", touch);
    await row.dispatchEvent("click");
    await page.clock.fastForward(250);
  } else {
    await row.click({ button: "right" });
  }
  const menu = page.getByRole("menu");
  await expect(menu.getByRole("menuitem", { name: "Copy link" })).toBeVisible();
  await expect(menu.getByRole("menuitem", { name: "Close Thread" })).toBeEnabled();
  await capture();
  await menu.getByRole("menuitem", { name: "Close Thread" }).click();
  await expect(page.getByRole("dialog", { name: "Close Thread?" })).toBeVisible();
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(page).toHaveURL(/\/threads\/demo$/);
});
