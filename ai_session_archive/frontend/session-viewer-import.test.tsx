// @vitest-environment happy-dom

import { MemoryRouter } from "react-router";
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";

import { mountWithMantine } from "../../util/frontend/testing/react";
import type { SessionBrowserApi } from "./api";
import type { SessionSummary, SessionVersion } from "./openapi_schema";
import { App } from "./app";
import { createSessionSummary, sessionFixtureApi } from "./testing/fixtures/session-data";
import {
  cleanupViewer,
  findControl,
  findProgressBar,
  findVersionMenuItem,
  flush,
  renderViewer,
  scrollToEarlierRecords,
  toggleConversationOptions,
  waitForQueriesToSettle,
} from "./testing/viewer";

afterEach(cleanupViewer);

it("shows captured machines, readable records, malformed raw lines, and older versions", async () => {
  const view = await renderViewer(sessionFixtureApi);

  expect(view.textContent).toContain("ThinkPad");
  expect(view.querySelector('header [aria-label="Import progress by machine"]')).not.toBeNull();
  expect(view.querySelector('[aria-label="Syncing ThinkPad"]')).toBeNull();
  expect(view.textContent).toContain("27/31");
  expect(view.textContent).toContain("11/12 · 1 failed");
  expect(view.textContent).toContain("72/198 snapshots remaining");
  expect(view.textContent).toContain("Rugged");
  expect(view.querySelector('[role="status"][aria-label="Complete fixture machine synced"]')).not.toBeNull();
  expect(view.querySelector('[role="progressbar"][aria-label^="Complete fixture machine"]')).toBeNull();
  expect(view.textContent).not.toContain("Snapshots: 3 of 5 registered complete");
  expect(findControl(view, "Import details").getAttribute("href")).toBe("/?view=import-progress");

  const thinkpadProgress = findProgressBar(view, "ThinkPad");
  expect(thinkpadProgress.getAttribute("aria-valuenow")).toBe("27");
  expect(thinkpadProgress.getAttribute("aria-valuemax")).toBe("31");
  expect(thinkpadProgress.getAttribute("aria-valuetext")).toBe(
    "27 processed, 4 pending, 0 failed of 31 inventoried file entries"
  );
  const atlasProgress = findProgressBar(view, "Atlas");
  expect(atlasProgress.getAttribute("aria-valuenow")).toBe("11");
  expect(atlasProgress.getAttribute("aria-valuemax")).toBe("12");
  expect(atlasProgress.getAttribute("aria-valuetext")).toBe(
    "11 processed, 0 pending, 1 failed of 12 inventoried file entries"
  );
  expect(atlasProgress.classList.contains("session-import-machine-progress-active")).toBe(false);
  const snapshotProgress = view.querySelector<HTMLElement>(
    '[role="progressbar"][aria-label="Rugged snapshot progress"]'
  );
  expect(snapshotProgress?.getAttribute("aria-valuenow")).toBe("126");
  expect(snapshotProgress?.getAttribute("aria-valuemax")).toBe("198");
  expect(snapshotProgress?.getAttribute("aria-valuetext")).toBe("126 of 198 registered snapshots complete, 0 failed");
  expect(snapshotProgress?.classList.contains("session-import-machine-progress-active")).toBe(true);
  expect(snapshotProgress?.querySelector(".session-import-machine-progress-pending")).not.toBeNull();
  expect(view.textContent).toContain("Compare two captured versions");
  expect(view.textContent).toContain("I found two snapshots for this session.");
  await toggleConversationOptions(view);
  const latestCapture = findVersionMenuItem(view, "codex-version-2");
  expect(latestCapture.getAttribute("aria-checked")).toBe("true");
  expect(latestCapture.textContent).toContain("Latest captured");
  await toggleConversationOptions(view);

  const malformed = view.querySelector<HTMLElement>('[data-event-ordinal="3"]');
  expect(malformed?.textContent).toContain("Malformed JSONL");
  await act(async () => findControl(malformed!, "Raw JSONL record").click());
  expect(malformed!.querySelector(".cm-content")?.textContent).toBe('{"type":"response_item","payload":');

  expect(view.querySelector('[data-event-ordinal="1"]')).toBeNull();
  await scrollToEarlierRecords(view);
  expect(view.querySelector('[data-event-ordinal="1"]')).not.toBeNull();
  const structured = view.querySelector('[data-event-ordinal="4"]');
  expect(structured?.textContent).toContain("Context compacted");
  expect(structured?.textContent).not.toContain("Structured record;");

  await toggleConversationOptions(view);
  const earlierCapture = findVersionMenuItem(view, "codex-version-1");
  await act(async () => {
    earlierCapture.click();
    await flush();
  });
  await waitForQueriesToSettle(view);
  expect(view.textContent).toContain("This is the earlier captured version.");
  expect(view.textContent).not.toContain("I found two snapshots for this session.");
});

it("shows full import details for all machines and returns to the filtered session", async () => {
  const sessionPath = "/sessions/codex-thread-1?machine=thinkpad&harness=codex&version=codex-version-1";
  const view = await renderViewer(sessionFixtureApi, sessionPath);

  await act(async () => {
    findControl(view, "Import details").click();
    await flush();
  });
  expect(view.textContent).toContain("Import progress details");
  expect(view.textContent).toContain("Snapshots: 3 of 5 registered complete");
  expect(view.textContent).toContain("Codex metadata: 0 pending · 0 failed · 1 partial");
  expect(view.textContent).toContain("Complete fixture machine");
  expect(view.textContent).toContain("File counts cover entries inventoried so far");
  expect(findControl(view, "Back to sessions").getAttribute("href")).toBe(sessionPath);

  await act(async () => {
    findControl(view, "Back to sessions").click();
    await flush();
  });
  expect(view.textContent).toContain("Local agent sessions");
  expect(view.querySelector('input[aria-label="Filter by machine"]')).toHaveProperty("value", "ThinkPad");
  expect(view.textContent).toContain("This is the earlier captured version.");
});

it("keeps an un-inventoried snapshot pending without a zero-denominator progress bar", async () => {
  const [fixtureMachine] = await sessionFixtureApi.listImportProgress();
  if (fixtureMachine === undefined) throw new Error("The session fixture has no import progress");

  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    async listImportProgress() {
      return [
        {
          ...fixtureMachine,
          machine_id: "new-machine",
          display_name: "New machine",
          known_snapshot_count: 1,
          completed_snapshot_count: 0,
          failed_snapshot_count: 0,
          codex_metadata_pending_snapshot_count: 0,
          codex_metadata_failed_snapshot_count: 0,
          codex_metadata_partial_snapshot_count: 0,
          oldest_unfinished_snapshot_at: "2026-10-28T17:00:00Z",
          oldest_unfinished_snapshot_state: "inventory_pending",
          processed_file_count: 0,
          pending_file_count: 0,
          failed_file_count: 0,
        },
      ];
    },
  };
  const view = await renderViewer(api);

  expect(view.querySelector('[aria-label="Syncing New machine"]')).toBeNull();
  expect(view.textContent).toContain("1/1 snapshots remaining");
  const snapshotProgress = view.querySelector<HTMLElement>(
    '[role="progressbar"][aria-label="New machine snapshot progress"]'
  );
  expect(snapshotProgress?.getAttribute("aria-valuenow")).toBe("0");
  expect(snapshotProgress?.getAttribute("aria-valuemax")).toBe("1");
  expect(snapshotProgress?.classList.contains("session-import-machine-progress-active")).toBe(true);
  expect(snapshotProgress?.querySelector(".session-import-machine-progress-pending")).not.toBeNull();

  await act(async () => {
    findControl(view, "Import details").click();
    await flush();
  });
  expect(view.textContent).toContain("Snapshots: 0 of 1 registered complete");
  expect(view.textContent).toContain("Inventory pending");
  expect(view.textContent).toContain("No file entries inventoried yet.");
  expect(view.textContent).toContain("File entries: 0 processed · 0 pending · 0 failed");
  expect(view.querySelectorAll('[role="progressbar"]')).toHaveLength(0);
});

it("distinguishes inventory, failed and missing imports from an empty captured version", async () => {
  function summary(
    id: string,
    title: string,
    transcript_status: SessionSummary["transcript_status"],
    version_count = 0,
    latest_version_id: string | null = null,
    latest_version_record_count: number | null = null
  ): SessionSummary {
    return createSessionSummary({
      id,
      machine_id: "thinkpad",
      harness: "codex",
      session_kind: "main",
      title,
      latest_version_id,
      version_count,
      latest_version_record_count,
      transcript_status,
    });
  }

  const sessions = [
    summary("pending", "Inventory-only placeholder", "pending"),
    summary("failed", "Failed import placeholder", "failed"),
    summary("unavailable", "Unavailable source placeholder", "unavailable"),
    summary("empty", "Captured empty transcript", "captured", 1, "empty-version", 0),
  ];
  const emptyVersion: SessionVersion = {
    id: "empty-version",
    captured_at: "2026-10-28T17:00:00Z",
    sha256: "a".repeat(64),
    byte_size: 0,
    source_path: "/archive/empty.jsonl",
    complete: true,
    parse_issue_count: 0,
    snapshot_id: "empty-fixture",
  };
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listSessions() {
      return Promise.resolve({ data: sessions, next_cursor: null });
    },
    getSession(sessionId) {
      const session = sessions.find(({ id }) => id === sessionId);
      if (session === undefined) throw new Error(`Unknown fixture session ${sessionId}`);
      return Promise.resolve(session);
    },
    listVersions(sessionId) {
      return Promise.resolve(sessionId === "empty" ? [emptyVersion] : []);
    },
    listEvents() {
      return Promise.resolve({ data: [], next_cursor: null });
    },
  };
  const view = await renderViewer(api);

  expect(findControl(view, "Inventory-only placeholder").textContent).toContain("Inventory only");
  expect(findControl(view, "Failed import placeholder").textContent).toContain("Import failed");
  expect(findControl(view, "Unavailable source placeholder").textContent).toContain("No captured version");
  expect(findControl(view, "Captured empty transcript").textContent).toContain("Latest capture empty");
  expect(view.textContent).toContain("Restic inventory found a file, but no transcript version has been imported yet.");

  await act(async () => {
    findControl(view, "Failed import placeholder").click();
    await flush();
  });
  await waitForQueriesToSettle(view);
  expect(view.textContent).toContain("Importing an inventoried file failed, so no transcript version is available.");

  await act(async () => {
    findControl(view, "Unavailable source placeholder").click();
    await flush();
  });
  await waitForQueriesToSettle(view);
  expect(view.textContent).toContain("Inventory alone does not establish that a usable file was captured");

  await act(async () => {
    findControl(view, "Captured empty transcript").click();
    await flush();
  });
  await waitForQueriesToSettle(view);
  expect(view.textContent).toContain("This captured version contains no JSONL records.");
});

it("refreshes import progress on demand and polls automatically", async () => {
  const fixtureProgress = await sessionFixtureApi.listImportProgress();
  let requests = 0;
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listImportProgress() {
      requests += 1;
      return Promise.resolve(
        fixtureProgress.map((machine) => ({
          ...machine,
          processed_file_count: 26 + requests,
        }))
      );
    },
  };
  vi.useFakeTimers();
  const { container } = await mountWithMantine(
    <MemoryRouter initialEntries={["/?view=import-progress"]}>
      <App api={api} />
    </MemoryRouter>
  );
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
  expect(requests).toBe(1);
  expect(container.textContent).toContain("27 processed");

  await act(async () => {
    findControl(container, "Refresh").click();
    await Promise.resolve();
  });
  expect(requests).toBe(2);
  expect(container.textContent).toContain("28 processed");

  await act(async () => vi.advanceTimersByTimeAsync(10_000));
  expect(requests).toBe(3);
  expect(container.textContent).toContain("29 processed");
});

it("lets the session list refresh separately from import progress", async () => {
  let sessionListRequests = 0;
  let importProgressRequests = 0;
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listImportProgress(signal) {
      importProgressRequests += 1;
      return sessionFixtureApi.listImportProgress(signal);
    },
    listSessions(query, signal) {
      sessionListRequests += 1;
      return sessionFixtureApi.listSessions(query, signal);
    },
  };
  const view = await renderViewer(api);
  const requestsBeforeRefresh = sessionListRequests;
  const progressRequestsBeforeRefresh = importProgressRequests;

  await act(async () => {
    findControl(view, "Refresh session list").click();
    await flush();
  });

  expect(sessionListRequests).toBe(requestsBeforeRefresh + 1);
  expect(importProgressRequests).toBe(progressRequestsBeforeRefresh);
  expect(findControl(view, "Import details")).toBeDefined();
});
