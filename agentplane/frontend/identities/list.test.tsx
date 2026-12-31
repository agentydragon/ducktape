// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../../util/frontend/testing/react";
import {
  IdentitySchema,
  PolicyBindingSchema,
  PolicySetSchema,
  type Identity,
} from "../../policy/api/policy_service_pb";
import type { StreamStatus } from "../transport/stream_status";
import { liveStream, streamOutage } from "../testing/stream_status";
import { createAppQueryClient } from "../transport/query";
import { IdentityList } from "./list";

const mocks = vi.hoisted(() => ({ identities: vi.fn(), resources: vi.fn(), remove: vi.fn(), check: vi.fn() }));
vi.mock("../policy/watch", () => ({ useIdentities: mocks.identities, usePolicyResources: mocks.resources }));
vi.mock("../egress/credential_watch", () => ({ useCredentialMetadata: () => new Map() }));
vi.mock("./client", () => ({ deleteIdentity: mocks.remove, checkIdentityDelete: mocks.check }));
let container: HTMLDivElement;
afterEach(async () => {
  await cleanupMounted();
  vi.clearAllMocks();
});

const identities = ["referenced-identity", "unreferenced-identity"].map((name) =>
  create(IdentitySchema, { identity: { namespace: "fake-policies", name, uid: `uid-${name}` } })
);
const standingGrant = create(PolicyBindingSchema, {
  identity: { namespace: "fake-policies", name: "standing-grant", uid: "uid-standing-grant" },
  spec: {
    subject: { selector: { case: "identity", value: { name: "referenced-identity", uid: "uid-referenced-identity" } } },
    policySetRefs: [{ uid: "base-uid" }],
  },
});

const baseSet = create(PolicySetSchema, {
  identity: { namespace: "fake-policies", name: "base-set", uid: "base-uid" },
});

type IdentityWatch = { identities: Identity[] | null; current: boolean; status: StreamStatus };
const CURRENT_IDENTITIES: IdentityWatch = { identities, current: true, status: liveStream("Identities") };

async function render(route: string, identityWatch = CURRENT_IDENTITIES): Promise<void> {
  mocks.identities.mockReturnValue(identityWatch);
  mocks.resources.mockReturnValue({
    resources: { bindings: [standingGrant], sets: [baseSet] },
    current: true,
    status: liveStream("Policy bindings"),
  });
  container = await renderWithMantine(
    <QueryClientProvider client={createAppQueryClient()}>
      <MemoryRouter initialEntries={[route]}>
        <IdentityList onOpen={() => {}} />
      </MemoryRouter>
    </QueryClientProvider>
  );
}
function listed(): string[] {
  return [...container.querySelectorAll("tbody tr td:first-child > div > :first-child")].map(
    (item) => item.textContent ?? ""
  );
}

it("watches every identity's bindings in one stream", async () => {
  await render("/identities");
  expect(mocks.resources).toHaveBeenCalledWith({ case: "everyIdentity", value: true }, undefined);
});

it("shows the policy sets each identity's own bindings name", async () => {
  await render("/identities");
  const sets = (name: string) => {
    const row = [...container.querySelectorAll("tbody tr")].find(
      (candidate) => candidate.querySelector("td:first-child > div > :first-child")?.textContent === name
    );
    if (!row) throw new Error(`Missing row ${name}`);
    // The phone layout folds the same column under the name, so each row renders it twice.
    return new Set(
      [...row.querySelectorAll('[aria-label="Effective policy sets"] li')].map((item) => item.textContent)
    );
  };
  expect(sets("referenced-identity")).toEqual(new Set(["base-set"]));
  expect(sets("unreferenced-identity")).toEqual(new Set());
});

it.each([
  ["/identities", ["referenced-identity", "unreferenced-identity"]],
  ["/identities?unreferenced=1", ["unreferenced-identity"]],
])("lists %s as %j", async (route, names) => {
  await render(route);
  expect(listed()).toEqual(names);
});

function trash(name: string): HTMLButtonElement {
  const found = container.querySelector<HTMLButtonElement>(`button[aria-label='Delete ${name}']`);
  if (!found) throw new Error(`no delete control for ${name}`);
  return found;
}

function confirmButton(): HTMLButtonElement {
  const found = [...document.querySelectorAll("button")].find((item) => item.textContent === "Delete");
  if (!found) throw new Error("no Delete confirm button");
  return found;
}

it("deletes from its row after the dry run and confirmation", async () => {
  mocks.check.mockResolvedValue({ case: "allowed" });
  mocks.remove.mockResolvedValue({ case: "deleted" });
  await render("/identities");
  await act(async () => trash("unreferenced-identity").click());
  expect(mocks.check).toHaveBeenCalledWith(identities[1]);
  expect(mocks.remove).not.toHaveBeenCalled();
  await act(async () => confirmButton().click());
  expect(mocks.remove).toHaveBeenCalledWith(identities[1]);
});

it("keeps every row's trash enabled and withholds the confirm when the dry run refuses", async () => {
  mocks.check.mockResolvedValue({
    case: "referenced",
    references: [{ kind: "PolicyBinding", name: "standing-grant" }],
  });
  await render("/identities");
  expect(trash("referenced-identity").disabled).toBe(false);
  await act(async () => trash("referenced-identity").click());
  expect(confirmButton().disabled).toBe(true);
  expect(mocks.remove).not.toHaveBeenCalled();
});

it("waits for the identities, named for their watch", async () => {
  await render("/identities", { identities: null, current: false, status: streamOutage("Identities", "degraded") });
  expect(container.querySelector('[role="status"][aria-busy="true"]')?.getAttribute("aria-label")).toBe(
    "Waiting for Identities"
  );
  // The table's header stays; no rows claim it is empty.
  expect(container.querySelector("thead")).not.toBeNull();
  expect(container.querySelectorAll('tbody:not([role="status"])')).toHaveLength(0);
});

it("keeps the rows through an outage, marked Last seen, and holds every delete until they are current", async () => {
  await render("/identities", { identities, current: false, status: streamOutage("Identities", "degraded") });
  expect(listed()).toEqual(["referenced-identity", "unreferenced-identity"]);
  expect(container.querySelector(".agentplane-last-seen")?.getAttribute("data-stale")).toBe("true");
  expect(trash("unreferenced-identity").disabled).toBe(true);
});
