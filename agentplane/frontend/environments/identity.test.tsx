// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type JSX } from "react";
import { MemoryRouter } from "react-router";
import { beforeEach, afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, mountWithMantine } from "../../../util/frontend/testing/react";

import { stubRpcWatchFetch } from "../testing/rpc_watch";
import {
  EnvironmentService,
  EnvironmentDescriptorSchema,
} from "../../controlplane/environments/api/environment_service_pb";
import { createAppQueryClient } from "../transport/query";
import { EnvironmentIdentity } from "./identity";

const calls = vi.hoisted(() => ({
  set: vi.fn(async (_target: unknown, _identity: { name: string; uid: string } | null) => {}),
  identities: [{ identity: { name: "next-identity", uid: "next-uid" } }],
}));
vi.mock("./client", () => ({ setEnvironmentIdentity: calls.set }));
vi.mock("../policy/watch", () => ({
  useIdentities: () => ({ identities: calls.identities, current: true }),
}));

function environment(stopped: boolean) {
  return create(EnvironmentDescriptorSchema, {
    name: "box",
    uid: "box-uid",
    identityName: "prior-identity",
    identityUid: "prior-uid",
    observedState: { stopStage: stopped ? "Stopped" : "" },
  });
}

async function selectNext(container: HTMLDivElement): Promise<void> {
  const field = identityField(container);
  if (!field) throw new Error("missing identity selector");
  await act(async () => field.click());
  const list = document.getElementById(field.getAttribute("aria-controls") ?? "");
  const option = [...(list?.querySelectorAll<HTMLElement>('[role="option"]') ?? [])].find(
    (node) => node.textContent === "next-identity"
  );
  if (!option) throw new Error("missing next identity option");
  await act(async () => option.click());
}

function identityField(container: HTMLDivElement): HTMLInputElement | null {
  const label = [...container.querySelectorAll("label")].find((node) => node.textContent === "Identity for next start");
  return label?.control instanceof HTMLInputElement ? label.control : null;
}

let queryClient = createAppQueryClient();
function withQueries(node: JSX.Element): JSX.Element {
  return (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>{node}</MemoryRouter>
    </QueryClientProvider>
  );
}

beforeEach(() => {
  queryClient = createAppQueryClient();
  stubRpcWatchFetch(EnvironmentService.method.watchEnvironmentIdentityRecord, (watch) => watch.send({}));
});
afterEach(async () => {
  await cleanupMounted();
  vi.unstubAllGlobals();
  calls.set.mockReset();
  calls.identities = [{ identity: { name: "next-identity", uid: "next-uid" } }];
});

it("shows the requested identity and checked credential without a running change control", async () => {
  const { served } = stubRpcWatchFetch(EnvironmentService.method.watchEnvironmentIdentityRecord, (watch) =>
    watch.send({ identity: { name: "prior-identity" } })
  );
  const { container } = await mountWithMantine(
    withQueries(<EnvironmentIdentity environment={environment(false)} current />)
  );
  expect(container.textContent).toContain("Current: prior-identity");
  expect(container.textContent).toContain("Credential at last check: prior-identity");
  await act(async () => served[0]!.send({}));
  expect(container.textContent).toContain("no retained credential");
  await act(async () => served[0]!.send({ identity: { name: "next-identity" } }));
  expect(container.textContent).toContain("Credential at last check: next-identity");
  expect(identityField(container)).toBeNull();
});

it("warns before a stopped change and preserves an admission refusal after the stop state changes", async () => {
  calls.set.mockRejectedValueOnce(
    new ConnectError("spec.identity changes only while nothing runs", Code.FailedPrecondition)
  );
  const { container, rerender } = await mountWithMantine(
    withQueries(<EnvironmentIdentity environment={environment(true)} current />)
  );
  await selectNext(container);
  expect(container.textContent).toContain("earlier agents left in this workspace");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "Change identity");
  if (!button) throw new Error("missing change button");
  await act(async () => button.click());
  expect(calls.set).toHaveBeenCalledWith(expect.objectContaining({ uid: "box-uid" }), {
    name: "next-identity",
    uid: "next-uid",
  });
  await rerender(withQueries(<EnvironmentIdentity environment={environment(false)} current />));
  expect(identityField(container)).toBeNull();
  expect(container.textContent).toContain("spec.identity changes only while nothing runs");
});

it("requires explicitly selecting a same-name replacement before rebinding", async () => {
  const descriptor = environment(true);
  const { container, rerender } = await mountWithMantine(
    withQueries(<EnvironmentIdentity environment={descriptor} current />)
  );
  await selectNext(container);
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "Change identity")!;
  expect(button.disabled).toBe(false);
  calls.identities = [{ identity: { name: "next-identity", uid: "replacement-uid" } }];
  await rerender(withQueries(<EnvironmentIdentity environment={descriptor} current />));
  expect(button.disabled).toBe(true);
  expect(container.textContent).toContain("Choose the current Identity again.");
  await selectNext(container);
  await act(async () => button.click());
  expect(calls.set).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ uid: "box-uid" }), {
    name: "next-identity",
    uid: "replacement-uid",
  });
});

it("can still clear a legacy binding without a verified UID", async () => {
  const { container } = await mountWithMantine(
    withQueries(<EnvironmentIdentity environment={environment(true)} current />)
  );
  const clear = container.querySelector<HTMLButtonElement>('button[aria-label="Clear Identity selection"]')!;
  await act(async () => clear.click());
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "Change identity")!;
  await act(async () => button.click());
  expect(calls.set).toHaveBeenCalledWith(expect.objectContaining({ uid: "box-uid" }), null);
});
