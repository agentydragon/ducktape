// @vitest-environment happy-dom
import type { JSX } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../util/frontend/testing/react";
import { liveStream } from "../testing/stream_status";
import { ReferenceDirectoryProvider } from "./directory";
import { EnvironmentLink, IdentityLink, SessionLink } from "./links";

const sources = vi.hoisted(() => ({
  environments: null as { snapshot: { uid: string; name: string }[] | null } | null,
  identities: null as { identity: { uid: string; name: string } }[] | null,
  sessions: null as Map<string, { name?: string }> | null,
  /** Whether the directory watched Identities, render by render. */
  identityWatches: [] as boolean[],
}));
vi.mock("../environments/live", () => ({
  useOptionalEnvironmentsLive: () =>
    sources.environments && { ...sources.environments, stream: liveStream("Environments") },
}));
vi.mock("../policy/watch", () => ({
  useIdentitiesWhile: (watching: boolean) => {
    sources.identityWatches.push(watching);
    return watching
      ? { identities: sources.identities, status: liveStream("Identities") }
      : { identities: null, status: null };
  },
}));
vi.mock("../sessions/live", () => ({
  useSessionInventory: () => ({ metadata: sources.sessions, stream: liveStream("Sessions") }),
}));

afterEach(async () => {
  await cleanupMounted();
  sources.environments = null;
  sources.identities = null;
  sources.sessions = null;
  sources.identityWatches = [];
});

async function render(node: JSX.Element, directory = true): Promise<HTMLDivElement> {
  return renderWithMantine(
    <MemoryRouter>{directory ? <ReferenceDirectoryProvider>{node}</ReferenceDirectoryProvider> : node}</MemoryRouter>
  );
}

function link(container: HTMLElement): { text: string; href: string | null } | null {
  const anchor = container.querySelector("a");
  return anchor && { text: anchor.textContent, href: anchor.getAttribute("href") };
}

function seed(): void {
  sources.environments = { snapshot: [{ uid: "uid-found-environment", name: "found-environment" }] };
  sources.identities = [{ identity: { uid: "uid-found-identity", name: "found-identity" } }];
  sources.sessions = new Map([
    ["uid-named-session", { name: "Named session" }],
    ["uid-untitled-session", {}],
  ]);
}

it.each([
  [
    <EnvironmentLink uid="uid-found-environment" recordedName="recorded" />,
    "found-environment",
    "/environments/found-environment",
  ],
  [<IdentityLink uid="uid-found-identity" />, "found-identity", "/identities/found-identity"],
  [<SessionLink id="uid-named-session" />, "Named session", "/sessions/uid-named-session"],
  [<SessionLink id="uid-untitled-session" />, "Session uid-unti", "/sessions/uid-untitled-session"],
  // A Session the metadata watch does not list has no title, but still exists.
  [<SessionLink id="uid-unlisted-session" />, "Session uid-unli", "/sessions/uid-unlisted-session"],
])("links a resolved reference by its current name", async (node, text, href) => {
  seed();
  expect(link(await render(node))).toEqual({ text, href });
});

it.each([
  [<EnvironmentLink uid="uid-gone-environment" recordedName="recorded-environment" />, "recorded-environment"],
  [<IdentityLink uid="uid-gone-identity" />, "Identity uid-gone"],
])("strikes through a reference its complete set no longer holds, unlinked", async (node, text) => {
  seed();
  const container = await render(node);
  expect(link(container)).toBeNull();
  const label = container.querySelector("[title]");
  expect(label?.textContent).toBe(text);
  expect(label?.getAttribute("title")).toMatch(/no longer exists$/);
});

it.each([
  [<EnvironmentLink uid="uid-environment" />, "Waiting for Environments"],
  [<IdentityLink uid="uid-identity" />, "Waiting for Identities"],
  [<SessionLink id="uid-session" />, "Waiting for Sessions"],
])("names the stream it waits for before its first complete set", async (node, waiting) => {
  sources.environments = { snapshot: null };
  const container = await render(node);
  expect(link(container)).toBeNull();
  expect(container.querySelector('[role="status"]')?.getAttribute("aria-label")).toBe(waiting);
});

it.each([
  [<EnvironmentLink uid="uid-environment" recordedName="recorded-environment" />, "recorded-environment", null],
  [<IdentityLink uid="uid-identity" />, "Identity uid-iden", null],
  [<SessionLink id="uid-session" />, "Session uid-sess", "/sessions/uid-session"],
])("shows what the record holds where no directory is mounted", async (node, text, href) => {
  const container = await render(node, false);
  expect(container.querySelector(".mantine-Text-root")?.textContent).toBe(text);
  expect(link(container)?.href ?? null).toBe(href);
});

it("watches Identities only while an Identity reference is on screen", async () => {
  seed();
  const { rerender } = await mountWithMantine(
    <MemoryRouter>
      <ReferenceDirectoryProvider>
        <EnvironmentLink uid="uid-found-environment" />
      </ReferenceDirectoryProvider>
    </MemoryRouter>
  );
  expect(sources.identityWatches).not.toContain(true);
  await rerender(
    <MemoryRouter>
      <ReferenceDirectoryProvider>
        <IdentityLink uid="uid-found-identity" />
      </ReferenceDirectoryProvider>
    </MemoryRouter>
  );
  expect(sources.identityWatches.at(-1)).toBe(true);
  await rerender(
    <MemoryRouter>
      <ReferenceDirectoryProvider>
        <EnvironmentLink uid="uid-found-environment" />
      </ReferenceDirectoryProvider>
    </MemoryRouter>
  );
  expect(sources.identityWatches.at(-1)).toBe(false);
});
