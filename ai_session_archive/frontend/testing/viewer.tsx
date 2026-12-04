import { MemoryRouter } from "react-router";
import { expect, vi } from "vitest";
import { type ReactNode, act } from "react";

import { cleanupMounted, mountWithMantine } from "../../../util/frontend/testing/react";
import type { SessionBrowserApi } from "../api";
import { App } from "../app";

export async function mountAndSettle(node: ReactNode): Promise<HTMLDivElement> {
  const { container } = await mountWithMantine(node);
  await act(async () => flush());
  await waitForQueriesToSettle(container);
  return container;
}

export function renderViewer(api: SessionBrowserApi, initialPath = "/"): Promise<HTMLDivElement> {
  return mountAndSettle(
    <MemoryRouter initialEntries={[initialPath]}>
      <App api={api} />
    </MemoryRouter>
  );
}

export async function flush(): Promise<void> {
  await new Promise<void>((resolve) => setTimeout(resolve, 0));
}

export async function waitForQueriesToSettle(view: HTMLElement): Promise<void> {
  await vi.waitFor(async () => {
    await act(async () => {
      await flush();
    });
    for (const label of [
      "Loading sessions",
      "Loading selected session",
      "Loading captured versions",
      "Loading conversation records",
      "Loading parent session",
      "Loading child sessions",
    ]) {
      expect(view.querySelector(`[aria-label="${label}"]`)).toBeNull();
    }
  });
}

export async function scrollToEarlierRecords(view: HTMLElement): Promise<void> {
  const history = view.querySelector<HTMLElement>('[role="region"][aria-label="Conversation records"]')!;
  // Happy DOM has no layout; supply a visible viewport at the earlier-page boundary.
  const original = HTMLElement.prototype.getBoundingClientRect;
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    return this.closest('[aria-label="Conversation records"]') ? new DOMRect(0, 0, 640, 40) : original.call(this);
  });
  Object.defineProperty(history, "clientHeight", { configurable: true, value: 200 });
  await act(async () => {
    history.scrollTop = 0;
    history.dispatchEvent(new Event("scroll"));
    await flush();
  });
  await vi.waitFor(async () => {
    await act(async () => {
      await flush();
    });
    expect(history.getAttribute("data-layout-settled")).toBe("true");
  });
}

export async function toggleKind(view: HTMLElement, kind: string): Promise<void> {
  const checkbox = view.querySelector<HTMLInputElement>(`input[type="checkbox"][value="${kind}"]`);
  if (checkbox === null) throw new Error(`Missing session-kind checkbox ${kind}`);
  await act(async () => {
    checkbox.click();
    await flush();
  });
  await waitForQueriesToSettle(view);
}

export async function openRelatedSessions(view: HTMLElement): Promise<HTMLElement> {
  const trigger = view.querySelector<HTMLButtonElement>(".session-browser-related-trigger");
  if (trigger === null) throw new Error("Could not find the related sessions trigger");
  await act(async () => {
    trigger.click();
    await flush();
  });
  const related = document.body.querySelector<HTMLElement>(
    '#session-browser-related-dropdown[aria-label="Related sessions"]'
  );
  if (related === null) throw new Error("Could not find the related sessions panel");
  await waitForQueriesToSettle(view);
  return related;
}

export function findControl(view: HTMLElement, text: string): HTMLButtonElement | HTMLAnchorElement {
  const control = [...view.querySelectorAll<HTMLButtonElement | HTMLAnchorElement>("button, a")].find(
    (item) => item.textContent?.includes(text) || item.getAttribute("aria-label") === text
  );
  if (control === undefined) throw new Error(`Could not find control containing ${JSON.stringify(text)}`);
  return control;
}

export async function toggleConversationOptions(view: HTMLElement): Promise<void> {
  await act(async () => {
    findControl(view, "Conversation options").click();
    await flush();
  });
}

export function findVersionMenuItem(view: HTMLElement, versionId: string): HTMLButtonElement {
  const trigger = findControl(view, "Conversation options");
  const menuId = trigger.getAttribute("aria-controls");
  if (trigger.getAttribute("aria-expanded") !== "true" || menuId === null) {
    throw new Error("Conversation options menu is not open");
  }
  const item = document
    .getElementById(menuId)
    ?.querySelector<HTMLButtonElement>(`[role="menuitemradio"][data-version-id="${versionId}"]`);
  if (item == null) throw new Error(`Could not find captured-version menu item ${JSON.stringify(versionId)}`);
  return item;
}

export function findProgressBar(view: HTMLElement, machineName: string): HTMLElement {
  const progressBar = [...view.querySelectorAll<HTMLElement>('[role="progressbar"]')].find(
    (item) => item.getAttribute("aria-label") === `${machineName} file-entry progress`
  );
  if (progressBar === undefined) throw new Error(`Could not find file-entry progress for ${machineName}`);
  return progressBar;
}

export async function cleanupViewer(): Promise<void> {
  await cleanupMounted();
  localStorage.removeItem("ai-session-archive-sidebar-width");
  vi.useRealTimers();
  vi.restoreAllMocks();
}
