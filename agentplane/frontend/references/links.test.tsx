// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, mountWithMantine, renderWithMantine } from "../../../util/frontend/testing/react";
import { liveStream } from "../testing/stream_status";
import { type Volume, VolumeSchema } from "../../controlplane/environments/api/environment_service_pb";
import { VolumePurpose } from "../../proto/volume_pb";
import { ReferenceDirectoryProvider } from "./directory";
import { EnvironmentLink, IdentityLink, SessionLink, VolumeLabel } from "./links";
import type { JSX } from "react";

const sources = vi.hoisted(() => ({
  environments: null as { snapshot: { uid: string; name: string }[] | null } | null,
  identities: null as { identity: { uid: string; name: string } }[] | null,
  sessions: null as Map<string, { name?: string }> | null,
  volumes: null as Volume[] | null,
  /** Whether the directory watched Identities and Volumes, render by render. */
  identityWatches: [] as boolean[],
  volumeWatches: [] as boolean[],
}));
vi.mock("../environments/live", () => ({
  useOptionalEnvironmentsLive: () =>
    sources.environments && { ...sources.environments, stream: liveStream("Environments") },
  useVolumeInventoryWhile: (watching: boolean) => {
    sources.volumeWatches.push(watching);
    return watching ? { volumes: sources.volumes, status: liveStream("Volumes") } : { volumes: null, status: null };
  },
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
  sources.volumes = null;
  sources.identityWatches = [];
  sources.volumeWatches = [];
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
  sources.volumes = [
    create(VolumeSchema, {
      uid: "uid-attached-volume",
      purpose: VolumePurpose.WORKSPACE,
      capacityBytes: 53687091200n,
      environmentUid: "uid-found-environment",
    }),
    create(VolumeSchema, {
      uid: "uid-unattached-volume",
      purpose: VolumePurpose.HARNESS_STORE,
      capacityBytes: 1073741824n,
    }),
  ];
}

it.each([
  {
    node: <EnvironmentLink uid="uid-found-environment" recordedName="recorded" />,
    text: "found-environment",
    href: "/environments/found-environment",
  },
  { node: <IdentityLink uid="uid-found-identity" />, text: "found-identity", href: "/identities/found-identity" },
  { node: <SessionLink id="uid-named-session" />, text: "Named session", href: "/sessions/uid-named-session" },
  { node: <SessionLink id="uid-untitled-session" />, text: "uid-unti", href: "/sessions/uid-untitled-session" },
  // A Session the metadata watch does not list has no title, but still exists.
  { node: <SessionLink id="uid-unlisted-session" />, text: "uid-unli", href: "/sessions/uid-unlisted-session" },
])("links a resolved reference by its current name", async ({ node, text, href }) => {
  seed();
  expect(link(await render(node))).toEqual({ text, href });
});

it.each([
  { node: <VolumeLabel uid="uid-attached-volume" />, text: "the workspace volume of found-environment" },
  { node: <VolumeLabel uid="uid-unattached-volume" />, text: "an unattached 1.0 GiB harness store volume" },
])("describes a resolved volume by what it holds and where", async ({ node, text }) => {
  seed();
  expect((await render(node)).querySelector(".mantine-Text-root")?.textContent).toBe(text);
});

it.each([
  {
    node: <EnvironmentLink uid="uid-gone-environment" recordedName="recorded-environment" />,
    text: "recorded-environment",
  },
  { node: <IdentityLink uid="uid-gone-identity" />, text: "uid-gone" },
  { node: <VolumeLabel uid="uid-gone-volume" />, text: "uid-gone" },
])("strikes through a reference its complete set no longer holds, unlinked", async ({ node, text }) => {
  seed();
  const container = await render(node);
  expect(link(container)).toBeNull();
  const label = container.querySelector("[title]");
  expect(label?.textContent).toBe(text);
  expect(label?.getAttribute("title")).toMatch(/no longer exists$/);
});

it.each([
  { node: <EnvironmentLink uid="uid-environment" />, waiting: "Waiting for Environments" },
  { node: <IdentityLink uid="uid-identity" />, waiting: "Waiting for Identities" },
  { node: <SessionLink id="uid-session" />, waiting: "Waiting for Sessions" },
  { node: <VolumeLabel uid="uid-volume" />, waiting: "Waiting for Volumes" },
])("names the stream it waits for before its first complete set", async ({ node, waiting }) => {
  sources.environments = { snapshot: null };
  const container = await render(node);
  expect(link(container)).toBeNull();
  expect(container.querySelector('[role="status"]')?.getAttribute("aria-label")).toBe(waiting);
});

it.each([
  {
    node: <EnvironmentLink uid="uid-environment" recordedName="recorded-environment" />,
    text: "recorded-environment",
    href: null,
  },
  { node: <IdentityLink uid="uid-identity" />, text: "uid-iden", href: null },
  { node: <SessionLink id="uid-session" />, text: "uid-sess", href: "/sessions/uid-session" },
  { node: <VolumeLabel uid="uid-volume" />, text: "uid-volu", href: null },
])("shows what the record holds where no directory is mounted", async ({ node, text, href }) => {
  const container = await render(node, false);
  expect(container.querySelector(".mantine-Text-root")?.textContent).toBe(text);
  expect(link(container)?.href ?? null).toBe(href);
});

it.each([
  { kind: "Identities", reference: <IdentityLink uid="uid-found-identity" />, watches: () => sources.identityWatches },
  { kind: "Volumes", reference: <VolumeLabel uid="uid-attached-volume" />, watches: () => sources.volumeWatches },
])("watches $kind only while a reference to one is on screen", async ({ reference, watches }) => {
  seed();
  const other = <EnvironmentLink uid="uid-found-environment" />;
  const tree = (node: JSX.Element) => (
    <MemoryRouter>
      <ReferenceDirectoryProvider>{node}</ReferenceDirectoryProvider>
    </MemoryRouter>
  );
  const { rerender } = await mountWithMantine(tree(other));
  expect(watches()).not.toContain(true);
  await rerender(tree(reference));
  expect(watches().at(-1)).toBe(true);
  await rerender(tree(other));
  expect(watches().at(-1)).toBe(false);
});
