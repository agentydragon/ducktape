// @vitest-environment happy-dom

import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";

import type { SessionBrowserApi } from "./api";
import type { SessionSummary } from "./openapi_schema";
import { createSessionSummary, sessionFixtureApi } from "./testing/fixtures/session-data";
import { cleanupViewer, findControl, flush, openRelatedSessions, renderViewer } from "./testing/viewer";

afterEach(cleanupViewer);

it("shows inferred subagent links and navigates to a placeholder parent", async () => {
  const view = await renderViewer(sessionFixtureApi, "/?kind=main&kind=subagent&kind=unknown");

  await act(async () => {
    findControl(view, "Inspect a local transcript").click();
    await flush();
  });
  const related = await openRelatedSessions(view);
  expect(related.textContent).toContain("Parent inferred from Claude subagent path");
  expect(related.textContent).toContain("Inferred Claude parent · session 12ab");

  await act(async () => {
    findControl(related, "Inferred Claude parent · session 12ab").click();
    await flush();
  });
  const parentRelated = await openRelatedSessions(view);
  expect(view.textContent).toContain("No transcript version is available. Inventory alone does not establish");
  expect(parentRelated.textContent).toContain("Inspect a local transcript");

  await act(async () => {
    findControl(parentRelated, "Inspect a local transcript").click();
    await flush();
  });
  const childRelated = await openRelatedSessions(view);
  expect(childRelated.textContent).toContain("Parent inferred from Claude subagent path");
  expect(view.textContent).toContain("Review this local conversation.");
});

it("shows unresolved native parent metadata without inventing a session link", async () => {
  const unresolvedSession = createSessionSummary({
    id: "codex-child-unresolved",
    machine_id: "thinkpad",
    harness: "codex",
    session_kind: "main",
    title: "Inspect native child transcript",
    parent_link_kind: "codex_parent_thread_id_unresolved",
    parent_native_session_id: "thread-parent-123",
  });
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listSessions(query) {
      if (query.parentSessionId !== undefined) return Promise.resolve({ data: [], next_cursor: null });
      return Promise.resolve({ data: [unresolvedSession], next_cursor: null });
    },
  };
  const view = await renderViewer(api);
  expect(view.querySelector<HTMLButtonElement>(".session-browser-related-trigger")?.getAttribute("aria-label")).toBe(
    "Related sessions (0 shown)"
  );
  const related = await openRelatedSessions(view);

  expect(related.textContent).toContain("Codex parent_thread_id is unresolved");
  expect(related.textContent).toContain("Native parent ID: thread-parent-123");
  expect(related.textContent).toContain("Parent session could not be resolved to a captured session.");
});

it("keeps native parent metadata reachable without counting an uncaptured parent relation", async () => {
  const metadataOnlySession = createSessionSummary({
    id: "codex-child-metadata-only",
    machine_id: "thinkpad",
    harness: "codex",
    session_kind: "main",
    title: "Inspect native metadata without a parent link",
    parent_native_session_id: "thread-parent-unlinked",
    parent_native_session_id_conflict: true,
    parent_native_session_id_candidates: ["thread-parent-unlinked", "thread-parent-candidate"],
  });
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listSessions(query) {
      if (query.parentSessionId !== undefined) return Promise.resolve({ data: [], next_cursor: null });
      return Promise.resolve({ data: [metadataOnlySession], next_cursor: null });
    },
  };
  const view = await renderViewer(api, `/sessions/${metadataOnlySession.id}`);
  const toggle = view.querySelector<HTMLButtonElement>(".session-browser-related-trigger");
  expect(toggle?.getAttribute("aria-label")).toBe("Related sessions (0 shown)");
  const related = await openRelatedSessions(view);

  expect(related.textContent).toContain("Native parent ID: thread-parent-unlinked");
  expect(related.textContent).toContain(
    "Conflicting native parent ID candidates: thread-parent-unlinked, thread-parent-candidate"
  );
  expect(related.textContent).toContain("Parent session could not be resolved to a captured session.");
  expect(related.querySelector("a")).toBeNull();
});

it("shows parent and child lookup failures instead of leaving loading indicators active", async () => {
  const session = createSessionSummary({
    id: "codex-child-unavailable-parent",
    machine_id: "thinkpad",
    harness: "codex",
    session_kind: "main",
    title: "Inspect a child with unavailable relations",
    parent_session_id: "missing-parent",
    parent_link_kind: "codex_parent_thread_id",
    parent_native_session_id: "thread-parent-missing",
  });
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listSessions(query) {
      if (query.parentSessionId !== undefined) return Promise.reject(new Error("child lookup failed"));
      return Promise.resolve({ data: [session], next_cursor: null });
    },
    getSession(sessionId) {
      if (sessionId === "missing-parent") return Promise.reject(new Error("parent lookup failed"));
      return sessionFixtureApi.getSession(sessionId);
    },
  };
  const view = await renderViewer(api, `/sessions/${session.id}`);
  const related = await openRelatedSessions(view);

  expect(related.textContent).toContain("Could not load parent session: parent lookup failed");
  expect(related.textContent).toContain("Could not load child sessions: child lookup failed");
  expect(related.querySelector('[aria-label="Loading parent session"]')).toBeNull();
  expect(related.querySelector('[aria-label="Loading child sessions"]')).toBeNull();
});

it("shows conflicting Codex native and parent IDs without inventing a parent link", async () => {
  const conflictingSession = createSessionSummary({
    id: "codex-child-conflicting",
    machine_id: "thinkpad",
    harness: "codex",
    session_kind: "main",
    title: "Inspect conflicting thread metadata",
    parent_link_kind: "codex_parent_thread_id_inconsistent",
    native_session_id_conflict: true,
    native_session_id_candidates: ["thread-child-a", "thread-child-b"],
    parent_native_session_id_conflict: true,
    parent_native_session_id_candidates: ["thread-parent-a", "thread-parent-b"],
  });
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listSessions(query) {
      if (query.parentSessionId !== undefined) return Promise.resolve({ data: [], next_cursor: null });
      return Promise.resolve({ data: [conflictingSession], next_cursor: null });
    },
  };
  const view = await renderViewer(api);
  const related = await openRelatedSessions(view);

  expect(view.textContent).toContain("Conflicting native session IDs");
  expect(view.textContent).toContain("Native session ID candidates: thread-child-a, thread-child-b");
  expect(related.textContent).toContain("Conflicting Codex parent_thread_id values");
  expect(related.textContent).toContain("Conflicting native parent ID candidates: thread-parent-a, thread-parent-b");
  expect(related.textContent).toContain("Parent session could not be resolved to a captured session.");
});

it("labels a resolved Codex parent_thread_id link and navigates to the captured parent", async () => {
  const parent = createSessionSummary({
    id: "codex-parent-session",
    machine_id: "thinkpad",
    harness: "codex",
    session_kind: "main",
    title: "Captured Codex parent",
  });
  const child: SessionSummary = {
    ...parent,
    id: "codex-child-session",
    title: "Captured Codex child",
    parent_session_id: parent.id,
    parent_link_kind: "codex_parent_thread_id",
    parent_native_session_id: "thread-parent-123",
  };
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listSessions(query) {
      return Promise.resolve({ data: query.parentSessionId === undefined ? [child] : [], next_cursor: null });
    },
    getSession(sessionId) {
      if (sessionId === child.id) return Promise.resolve(child);
      if (sessionId === parent.id) return Promise.resolve(parent);
      throw new Error(`Unknown fixture session ${sessionId}`);
    },
  };
  const view = await renderViewer(api);
  const related = await openRelatedSessions(view);

  expect(related.textContent).toContain("Parent linked from Codex parent_thread_id");
  expect(related.textContent).toContain("Native parent ID: thread-parent-123");
  await act(async () => {
    findControl(related, "Captured Codex parent").click();
    await flush();
  });
  await vi.waitFor(async () => {
    await act(async () => {
      await flush();
    });
    expect(view.querySelector("h2")?.textContent).toBe("Captured Codex parent");
    expect(view.querySelector(".session-browser-related-trigger")).toBeNull();
  });
});
