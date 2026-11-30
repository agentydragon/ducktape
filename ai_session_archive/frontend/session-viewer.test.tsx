// @vitest-environment happy-dom

import { RouterProvider, createMemoryRouter } from "react-router";
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";

import { ApiError, type SessionBrowserApi, httpApi } from "./api";
import { App } from "./app";
import { sessionFixtureApi } from "./testing/fixtures/session-data";
import {
  cleanupViewer,
  findControl,
  findVersionMenuItem,
  flush,
  mountAndSettle,
  openRelatedSessions,
  renderViewer,
  toggleConversationOptions,
  toggleKind,
  waitForQueriesToSettle,
} from "./testing/viewer";

afterEach(cleanupViewer);

it("hides guardian and subagent sessions by default and restores them with checkboxes", async () => {
  const requests = vi.fn(sessionFixtureApi.listSessions);
  const view = await renderViewer({ ...sessionFixtureApi, listSessions: requests });
  const sidebar = view.querySelector<HTMLElement>("#session-browser-sidebar")!;
  expect(sidebar.textContent).toContain("Compare two captured versions");
  expect(sidebar.textContent).not.toContain("Guardian automation fixture");
  expect(sidebar.textContent).not.toContain("Inspect a local transcript");
  expect(requests.mock.calls[0]?.[0].kinds).toEqual(["main", "unknown"]);

  await toggleKind(view, "guardian");
  expect(sidebar.textContent).toContain("Guardian automation fixture");
  expect(sidebar.textContent).not.toContain("Inspect a local transcript");
  await toggleKind(view, "subagent");
  expect(sidebar.textContent).toContain("Inspect a local transcript");
});

it("restores kind filters from the URL and permits an empty selection without fetching all kinds", async () => {
  const requests = vi.fn(sessionFixtureApi.listSessions);
  const view = await renderViewer({ ...sessionFixtureApi, listSessions: requests }, "/?kind=guardian");
  const sidebar = view.querySelector<HTMLElement>("#session-browser-sidebar")!;
  expect(sidebar.textContent).toContain("Guardian automation fixture");
  expect(sidebar.textContent).not.toContain("Compare two captured versions");
  const listCalls = (): number => requests.mock.calls.filter(([query]) => query.parentSessionId === undefined).length;
  const previousCalls = listCalls();
  await toggleKind(view, "guardian");
  expect(sidebar.textContent).toContain("No captured sessions match these filters.");
  expect(listCalls()).toBe(previousCalls);
});

it("opens hidden session kinds through direct and related links without filtering related children", async () => {
  const view = await renderViewer(sessionFixtureApi, "/sessions/guardian-session");
  const sidebar = view.querySelector<HTMLElement>("#session-browser-sidebar")!;
  expect(sidebar.textContent).not.toContain("Guardian automation fixture");
  expect(view.querySelector("h2")?.textContent).toBe("Guardian automation fixture");
  const related = await openRelatedSessions(view);
  await act(async () => {
    findControl(related, "Compare two captured versions").click();
    await flush();
  });
  const parentRelated = await openRelatedSessions(view);
  expect(parentRelated.textContent).toContain("Guardian automation fixture");
});

it("sends each selected session kind as a repeated API parameter", async () => {
  const fetchMock = vi
    .spyOn(globalThis, "fetch")
    .mockResolvedValue(new Response(JSON.stringify({ data: [], next_cursor: null })));
  try {
    await httpApi.listSessions({ kinds: ["main", "guardian"], limit: 2 });
    const url = new URL(String(fetchMock.mock.calls[0]?.[0]), "https://archive.example");
    expect(url.searchParams.getAll("kind")).toEqual(["main", "guardian"]);
    expect(url.searchParams.get("limit")).toBe("2");
  } finally {
    fetchMock.mockRestore();
  }
});

it("resizes the session list from its accessible separator", async () => {
  const view = await renderViewer(sessionFixtureApi);
  const separator = view.querySelector<HTMLElement>('[role="separator"][aria-label="Resize session list"]');
  expect(separator).not.toBeNull();
  expect(separator?.getAttribute("aria-controls")).toBe("session-browser-sidebar");
  expect(separator?.getAttribute("aria-valuenow")).toBe("320");

  await act(async () => {
    separator!.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
  });
  expect(separator?.getAttribute("aria-valuenow")).toBe("336");

  await act(async () => {
    separator!.dispatchEvent(new KeyboardEvent("keydown", { key: "End", bubbles: true }));
  });
  expect(separator?.getAttribute("aria-valuenow")).toBe("520");
});

it("opens and closes the mobile session list with Escape", async () => {
  const view = await renderViewer(sessionFixtureApi);
  const toggle = view.querySelector<HTMLButtonElement>(".session-browser-mobile-toggle");
  const sidebar = view.querySelector<HTMLElement>("#session-browser-sidebar");
  expect(toggle).not.toBeNull();
  expect(sidebar).not.toBeNull();
  expect(toggle?.getAttribute("aria-expanded")).toBe("false");

  await act(async () => toggle!.click());
  expect(toggle?.getAttribute("aria-expanded")).toBe("true");
  expect(sidebar?.classList.contains("session-browser-sidebar-open")).toBe(true);

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  });
  expect(toggle?.getAttribute("aria-expanded")).toBe("false");
  expect(sidebar?.classList.contains("session-browser-sidebar-open")).toBe(false);
});

it("opens related sessions from the title and counts the represented parent", async () => {
  const view = await renderViewer(sessionFixtureApi, "/sessions/claude-session-1");
  await act(async () => {
    await flush();
    await flush();
  });

  const toggle = view.querySelector<HTMLButtonElement>(".session-browser-related-trigger");
  expect(toggle?.getAttribute("aria-label")).toBe("Related sessions (1 shown)");
  expect(toggle?.querySelector(".session-browser-related-count")?.textContent).toBe("1");
  expect(toggle?.getAttribute("aria-expanded")).toBe("false");

  const related = await openRelatedSessions(view);
  expect(toggle?.getAttribute("aria-expanded")).toBe("true");
  expect(related.textContent).toContain("Parent inferred from Claude subagent path");
  expect(related.textContent).toContain("Inferred Claude parent · session 12ab");
});

it("opens a direct session link outside the first page and restores the requested version and filters", async () => {
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listSessions(query, signal) {
      if (query.parentSessionId !== undefined) return sessionFixtureApi.listSessions(query, signal);
      return sessionFixtureApi.listSessions(query, signal).then((page) => ({
        ...page,
        data: page.data.filter((session) => session.id !== "codex-thread-1"),
      }));
    },
  };
  const view = await renderViewer(
    api,
    "/sessions/codex-thread-1?machine=thinkpad&harness=codex&version=codex-version-1"
  );

  expect(view.querySelector('select[aria-label="Filter by harness"]')).toHaveProperty("value", "codex");
  expect(view.querySelector('input[aria-label="Filter by machine"]')).toHaveProperty("value", "ThinkPad");
  await toggleConversationOptions(view);
  expect(findVersionMenuItem(view, "codex-version-1").getAttribute("aria-checked")).toBe("true");
  expect(view.querySelector('[aria-label="Session transcript"]')?.textContent).toContain(
    "This is the earlier captured version."
  );
});

it("keeps session selection in history for back and forward navigation", async () => {
  const router = createMemoryRouter([{ path: "*", element: <App api={sessionFixtureApi} /> }], {
    initialEntries: ["/sessions/codex-thread-1?kind=main&kind=subagent&kind=unknown"],
  });
  const container = await mountAndSettle(<RouterProvider router={router} />);
  await act(async () => {
    findControl(container, "Inspect a local transcript").click();
    await flush();
  });
  await waitForQueriesToSettle(container);
  expect(router.state.location.pathname).toBe("/sessions/claude-session-1");
  expect(container.querySelector('[aria-label="Session transcript"]')?.textContent).toContain(
    "Review this local conversation."
  );

  await act(async () => {
    await router.navigate(-1);
    await flush();
  });
  await waitForQueriesToSettle(container);
  expect(router.state.location.pathname).toBe("/sessions/codex-thread-1");
  expect(container.querySelector('[aria-label="Session transcript"]')?.textContent).toContain(
    "I found two snapshots for this session."
  );

  await act(async () => {
    await router.navigate(1);
    await flush();
  });
  await waitForQueriesToSettle(container);
  expect(router.state.location.pathname).toBe("/sessions/claude-session-1");
  expect(container.querySelector('[aria-label="Session transcript"]')?.textContent).toContain(
    "Review this local conversation."
  );
});

it("keeps a missing session link visible instead of silently selecting another session", async () => {
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    getSession(sessionId, signal) {
      if (sessionId === "missing") return Promise.reject(new ApiError(404, "Session not found"));
      return sessionFixtureApi.getSession(sessionId, signal);
    },
  };
  const view = await renderViewer(api, "/sessions/missing");
  expect(view.querySelector('[aria-label="Session transcript"]')?.textContent).toContain(
    "Could not load session missing: Session not found"
  );
  expect(view.querySelector('[aria-label="Session transcript"]')?.textContent).not.toContain(
    "I found two snapshots for this session."
  );
});

it("renders session and related-session navigation as shareable links without carrying the old version", async () => {
  const view = await renderViewer(
    sessionFixtureApi,
    "/sessions/claude-session-1?machine=atlas&harness=claude&kind=main&kind=subagent&version=claude-version-1"
  );
  await openRelatedSessions(view);
  const sidebar = view.querySelector('[aria-label="Session list"]');
  const parentLink = [...document.body.querySelectorAll<HTMLAnchorElement>('[aria-label="Related sessions"] a')].find(
    (link) => link.textContent?.includes("Inferred Claude parent")
  );
  const sidebarParentLink = [...(sidebar?.querySelectorAll<HTMLAnchorElement>("a") ?? [])].find((link) =>
    link.textContent?.includes("Inferred Claude parent")
  );
  const expectedParentPath = "/sessions/inferred-claude-parent?machine=atlas&harness=claude&kind=main&kind=subagent";
  expect(parentLink?.getAttribute("href")).toBe(expectedParentPath);
  expect(sidebarParentLink?.getAttribute("href")).toBe(expectedParentPath);
  expect(sidebar?.querySelector('a[aria-current="page"]')?.getAttribute("href")).toBe(
    "/sessions/claude-session-1?machine=atlas&harness=claude&kind=main&kind=subagent"
  );

  await act(async () => {
    parentLink!.click();
    await flush();
  });
  expect(view.querySelector<HTMLButtonElement>(".session-browser-related-trigger")?.getAttribute("aria-expanded")).toBe(
    "false"
  );
  await openRelatedSessions(view);
  const childLink = [...document.body.querySelectorAll<HTMLAnchorElement>('[aria-label="Related sessions"] a')].find(
    (link) => link.textContent?.includes("Inspect a local transcript")
  );
  expect(childLink?.getAttribute("href")).toBe(
    "/sessions/claude-session-1?machine=atlas&harness=claude&kind=main&kind=subagent"
  );
});

it("does not show a different transcript for an unavailable version URL", async () => {
  const view = await renderViewer(sessionFixtureApi, "/sessions/codex-thread-1?version=missing-version");
  const transcript = view.querySelector('[aria-label="Session transcript"]');
  expect(transcript?.textContent).toContain("Requested capture unavailable");
  expect(transcript?.textContent).not.toContain("I found two snapshots for this session.");
  await toggleConversationOptions(view);
  expect(document.body.textContent).toContain("Requested capture unavailable");
  await toggleConversationOptions(view);

  await act(async () => {
    findControl(view, "View current capture").click();
    await flush();
  });
  await waitForQueriesToSettle(view);
  expect(transcript?.textContent).toContain("I found two snapshots for this session.");
});
