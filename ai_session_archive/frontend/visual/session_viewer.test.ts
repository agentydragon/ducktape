/// <reference types="node" />
import { readFile } from "node:fs/promises";

import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";

import { inViewport, scrollIntoView, visual, type Viewport } from "../../../testing/frontend_visual/visual_page";
import type {} from "./session_viewer.fixture";

// The first case also starts Chromium.
vi.setConfig({ testTimeout: 60000 });

const wide: Viewport = { width: 1440, height: 1000, scale: 1 };
const phone: Viewport = { width: 390, height: 844, scale: 1 };
const tallPhone: Viewport = { ...phone, height: 1000 };
/** A session with a parent and 63 child sessions, beside the list with subagents shown. */
const RELATED = "/sessions/claude-session-1?kind=main&kind=subagent&kind=unknown";

async function openViewer(page: Page, path = "/"): Promise<void> {
  await page.evaluate((path) => window.sessionViewer.mountViewer(path), path);
  await expect(page.getByRole("heading", { name: "Local agent sessions" })).toBeVisible();
  await expectSettled(page);
}

const history = (page: Page) => page.getByRole("region", { name: "Conversation records", exact: true });
const expectSettled = (page: Page) => expect(history(page)).toHaveAttribute("data-layout-settled", "true");
const conversationOptions = (page: Page) => page.getByRole("button", { name: "Conversation options", exact: true });
const openSessionList = (page: Page) => page.getByRole("button", { name: "Session list", exact: true }).click();

async function bounds(target: Locator) {
  const box = await target.boundingBox();
  if (!box) throw new Error(`${target.toString()} isn't rendered`);
  return { ...box, right: box.x + box.width, bottom: box.y + box.height };
}

visual("session-list-and-import-progress", wide, async (page, capture) => {
  await openViewer(page);
  const progress = page.getByRole("region", { name: "Import progress by machine" });
  for (const text of ["ThinkPad", "Atlas", "Rugged", "72/198 snapshots remaining", "Complete fixture machine"]) {
    await expect(progress).toContainText(text);
  }
  await expect(progress.getByRole("status", { name: "Complete fixture machine synced" })).toBeVisible();
  await expect(progress).not.toContainText("Snapshots: 3 of 5 registered complete");
  await expect(page.getByRole("progressbar", { name: "Complete fixture machine snapshot progress" })).toHaveCount(0);
  const rugged = page.getByRole("progressbar", { name: "Rugged snapshot progress" });
  await expect(rugged).toHaveAttribute("aria-valuenow", "126");
  await expect(rugged).toHaveAttribute("aria-valuemax", "198");
  await expect(rugged).toHaveAttribute("aria-valuetext", "126 of 198 registered snapshots complete, 0 failed");
  const headingBounds = await bounds(page.getByRole("heading", { name: "Local agent sessions" }));
  const progressBounds = await bounds(progress);
  expect(progressBounds.x).toBeGreaterThan(headingBounds.right);
  expect(Math.abs(progressBounds.y - headingBounds.y)).toBeLessThan(30);

  await expect(page.getByRole("heading", { name: "Compare two captured versions" })).toBeVisible();
  await expect(history(page)).toContainText("I found two snapshots for this session.");
  await conversationOptions(page).click();
  await expect(page.locator('[role="menuitemradio"][data-version-id="codex-version-2"]')).toBeChecked();
  await expect(page.getByRole("menuitemradio", { name: /Latest captured/ })).toBeVisible();
  await capture({ checkpoint: "conversation_options" });
  await page.keyboard.press("Escape");

  await progress.getByRole("link", { name: "Import details" }).click();
  await expect(page.getByRole("heading", { name: "Import progress details" })).toBeVisible();
  await page.getByRole("link", { name: "Back to sessions" }).click();
  await expect(page.getByRole("heading", { name: "Local agent sessions" })).toBeVisible();
});

visual("compact-import-progress", phone, async (page, capture) => {
  await openViewer(page);
  const progress = page.getByRole("region", { name: "Import progress by machine" });
  await expect(progress).toContainText("27/31");
  await expect(progress).toContainText("Complete fixture machine");
  await expect(progress.getByRole("status", { name: "Complete fixture machine synced" })).toBeVisible();
  await expect(progress.getByRole("link", { name: "Import details" })).toBeVisible();
  const thinkpad = page.getByRole("progressbar", { name: "ThinkPad file-entry progress" });
  await expect(thinkpad).toHaveAttribute("aria-valuemax", "31");
  await inViewport(thinkpad);
  await expect(page.getByRole("button", { name: "Session list", exact: true })).toBeVisible();
  await capture({ target: page.locator("#app") });

  await conversationOptions(page).click();
  await inViewport(page.getByRole("menu"));
  await capture({ checkpoint: "conversation_options" });
  await page.keyboard.press("Escape");

  await openSessionList(page);
  const sidebar = page.getByRole("dialog", { name: "Session list" });
  await inViewport(sidebar);
  await inViewport(sidebar.getByRole("button", { name: "Refresh session list" }));
});

for (const [name, viewport] of [
  ["desktop", wide],
  ["mobile", phone],
] as const) {
  visual(`related-sessions-${name}`, viewport, async (page, capture) => {
    await openViewer(page, RELATED);
    const toggle = page.getByRole("button", { name: "Related sessions (51 shown, more available)" });
    await expect(toggle).toHaveText("51+");
    await toggle.click();
    const related = page.getByRole("region", { name: "Related sessions" });
    await expect(related).toContainText("Parent inferred from Claude subagent path");
    await expect(related).toContainText("Inferred Claude parent · session 12ab");
    await expect(related).toContainText("Inspect module 01");
    await expect(conversationOptions(page)).toBeVisible();
    await inViewport(page.locator(".session-browser-related-dropdown"));
    await capture();
  });

  visual(`session-kind-filters-${name}`, viewport, async (page, capture) => {
    await openViewer(page);
    if (viewport === phone) await openSessionList(page);
    const sidebar = page.locator("#session-browser-sidebar");
    const kind = (name: string) => sidebar.getByRole("checkbox", { name, exact: true });
    const session = (name: string) => sidebar.getByRole("link", { name });
    const refresh = sidebar.getByRole("button", { name: "Refresh session list" });
    const expectRefreshed = async () => {
      await expect(refresh).toBeEnabled();
      // The button is enabled again before its loading overlay leaves.
      await expect(refresh.locator(".mantine-Button-loader")).toHaveCount(0);
    };
    await expect(kind("Main sessions")).toBeChecked();
    await expect(kind("Unknown")).toBeChecked();
    await expect(kind("Guardian")).not.toBeChecked();
    await expect(kind("Subagents")).not.toBeChecked();
    await expect(session("Compare two captured versions")).toBeVisible();
    await expect(session("Guardian automation fixture")).toHaveCount(0);
    await expect(session("Inspect a local transcript")).toHaveCount(0);
    await expectRefreshed();
    await capture({ target: page.locator("#app") });
    await kind("Guardian").click();
    await expect(kind("Guardian")).toBeChecked();
    await kind("Subagents").click();
    await expect(kind("Subagents")).toBeChecked();
    await expect(session("Guardian automation fixture")).toBeVisible();
    await expect(session("Inspect a local transcript")).toBeVisible();
    await expectRefreshed();
    await capture({ checkpoint: "all_kinds", target: page.locator("#app") });
  });
}

for (const [name, viewport] of [
  ["desktop", { ...wide, height: 780 }],
  ["mobile", phone],
] as const) {
  visual(`long-child-list-${name}`, viewport, async (page, capture) => {
    await openViewer(page, RELATED);
    const toggle = page.getByRole("button", { name: /^Related sessions/ });
    await expect(toggle).toHaveText("51+");
    await toggle.click();
    const related = page.getByRole("region", { name: "Related sessions" });
    const children = page.getByRole("region", { name: "Child sessions" });
    await expect(related).toContainText("Inferred Claude parent · session 12ab");
    await expect(children).toContainText("Inspect module 01");
    await expect(history(page)).toContainText("The capture preserves the original JSONL records.");
    expect(await children.evaluate((element) => element.scrollHeight > element.clientHeight)).toBe(true);

    await related.getByRole("button", { name: "Load more child sessions" }).click();
    await expect(toggle).toHaveAccessibleName("Related sessions (64 shown)");
    await scrollIntoView(children.getByRole("link", { name: "Inspect module 63" }));
    await toggle.click();

    await inViewport(history(page));
    expect((await bounds(history(page))).height).toBeGreaterThanOrEqual(150);
    await expectSettled(page);
    expect(
      await history(page).evaluate((element) => element.scrollHeight - element.clientHeight - element.scrollTop),
      "distance from the latest record"
    ).toBeLessThanOrEqual(1);
    await capture({ checkpoint: "child_list_end", target: page.locator("#app") });
  });
}

const cwdAndDates = (page: Page) => {
  const transcript = page.getByRole("region", { name: "Session transcript", exact: true });
  return {
    cwd: transcript.getByText("/home/example/project", { exact: true }),
    dates: transcript.getByText(/^Started .*Last active/),
  };
};
const comparedSession = (page: Page) => page.getByRole("link", { name: /Compare two captured versions/ });

visual("compact-metadata-desktop", wide, async (page, capture) => {
  await openViewer(page);
  const row = comparedSession(page);
  const harness = row.getByText("Codex CLI", { exact: true });
  const resize = page.getByRole("separator", { name: "Resize session list", exact: true });
  await resize.press("End");
  const [wideHarness, date] = [await bounds(harness), await bounds(row.locator(".session-row-time"))];
  expect(Math.abs(wideHarness.y - date.y)).toBeLessThan(1);
  expect(wideHarness.right).toBeLessThanOrEqual(date.x);
  await resize.press("Home");
  const title = await bounds(row.getByText("Compare two captured versions", { exact: true }));
  expect((await bounds(harness)).y).toBeGreaterThanOrEqual(title.bottom);
  expect(await row.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  await capture({ checkpoint: "narrow_sidebar" });
  await resize.press("End");

  const { cwd, dates } = cwdAndDates(page);
  const [cwdBounds, datesBounds] = [await bounds(cwd), await bounds(dates)];
  expect(Math.abs(cwdBounds.y - datesBounds.y)).toBeLessThan(2);
  expect(cwdBounds.right).toBeLessThanOrEqual(datesBounds.x);
  await capture({ checkpoint: "conversation_metadata" });
});

visual("compact-metadata-mobile", tallPhone, async (page, capture) => {
  await openViewer(page);
  await openSessionList(page);
  await expect(comparedSession(page)).toBeVisible();
  await capture({ checkpoint: "sidebar" });
  await comparedSession(page).click();
  const { cwd, dates } = cwdAndDates(page);
  await expect(cwd).toBeVisible();
  await expect(dates).toBeVisible();
  await capture({ checkpoint: "conversation_metadata" });
});

interface Recording {
  version: number;
  layouts: {
    layout: {
      scopeId: string;
      viewId: string;
      viewport: { height: number };
      mountedRows: unknown[];
      plannedRows: unknown[];
      virtualRows: unknown[];
    };
  }[];
  marks: { name: string; detail: { kind: string } }[];
}
const MARK_PREFIX = "ai-session-archive:history:";
const countMarks = (page: Page) =>
  page.evaluate(
    (prefix) => performance.getEntriesByType("mark").filter(({ name }) => name.startsWith(prefix)).length,
    MARK_PREFIX
  );

for (const [name, viewport] of [
  ["desktop", wide],
  ["mobile", tallPhone],
] as const) {
  visual(`transcript-recording-${name}`, viewport, async (page, capture) => {
    await openViewer(page);
    expect(await countMarks(page)).toBe(0);
    const recorder = page.getByRole("button", { name: "Transcript recorder", exact: true });
    const activeRecorder = page.getByRole("button", { name: "Transcript recorder (recording)", exact: true });
    const item = (name: string) => page.getByRole("menuitem", { name, exact: true });
    await recorder.click();
    await expect(item("Start recording")).toBeVisible();
    await capture({ checkpoint: "idle_menu" });
    await item("Start recording").click();
    await activeRecorder.click();
    await expect(item("Mark a jump")).toBeVisible();
    await capture({ checkpoint: "recording_menu" });
    await item("Mark a jump").click();

    await conversationOptions(page).click();
    await page.locator('[role="menuitemradio"][data-version-id="codex-version-1"]').click();
    await expect(history(page)).toContainText("This is the earlier captured version.");
    await expectSettled(page);
    if (viewport === tallPhone) await openSessionList(page);
    await page.getByRole("link", { name: /Archive transcript UI work/ }).click();
    await expect(page.getByRole("heading", { name: "Archive transcript UI work" })).toBeVisible();
    await expectSettled(page);
    await history(page).locator("button[aria-expanded]").first().click();
    await expectSettled(page);
    await activeRecorder.click();
    const [download] = await Promise.all([page.waitForEvent("download"), item("Stop and download recording").click()]);
    expect(download.suggestedFilename()).toMatch(/^ai-session-archive-history-recording-/);
    const text = await readFile(await download.path(), "utf8");
    const recording = JSON.parse(text) as Recording;
    expect(recording.version).toBe(4);
    const layouts = recording.layouts.map(({ layout }) => layout);
    expect(layouts.map(({ scopeId }) => scopeId)).toEqual(
      expect.arrayContaining([
        "archive:codex-thread-1\u0000codex-version-2",
        "archive:codex-thread-1\u0000codex-version-1",
        "archive:codex-work-fixture\u0000codex-work-version",
      ])
    );
    expect(new Set(layouts.map(({ viewId }) => viewId)).size).toBeGreaterThanOrEqual(3);
    const populated = layouts.filter(({ mountedRows }) => mountedRows.length);
    expect(populated.length).toBeGreaterThan(0);
    for (const layout of populated) expect(layout.viewport.height).toBeGreaterThan(0);
    expect(populated.some(({ plannedRows, virtualRows }) => plannedRows.length && virtualRows.length)).toBe(true);
    const markKinds = recording.marks.map(({ detail }) => detail.kind);
    expect(markKinds.filter((kind) => kind === "marker")).toHaveLength(1);
    expect(markKinds).toContain("click");
    for (const mark of recording.marks) expect(mark.name.startsWith(MARK_PREFIX)).toBe(true);
    expect(text, "the recording leaves out what the conversation says").not.toMatch(
      /I found two snapshots for this session|This is the earlier captured version/
    );
    await expect(recorder).toBeVisible();
    expect(await countMarks(page)).toBe(0);
    await capture({ checkpoint: "stopped" });
  });
}
