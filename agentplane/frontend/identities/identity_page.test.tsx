// @vitest-environment happy-dom
import { create, type MessageInitShape } from "@bufbuild/protobuf";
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
  type PolicySet,
} from "../../policy/api/policy_service_pb";
import { GrantSchema } from "../../policy/api/policy_types_pb";
import { IDENTITY_UID_LABEL } from "../policy/metadata";
import { createAppQueryClient } from "../transport/query";
import { liveStream, streamOutage } from "../testing/stream_status";
import { IdentityPage } from "./identity_page";

const mocks = vi.hoisted(() => ({
  identities: vi.fn(),
  resources: vi.fn(),
  remove: vi.fn(),
  check: vi.fn(),
  grant: vi.fn(),
  revoke: vi.fn(),
}));
vi.mock("../environments/live", () => ({
  useRequiredEnvironmentsLive: () => ({ snapshot: [] }),
  environmentInventoryFresh: () => true,
}));
vi.mock("../policy/watch", () => ({ useIdentities: mocks.identities, usePolicyResources: mocks.resources }));
vi.mock("../egress/credential_watch", () => ({ useCredentialMetadata: () => new Map() }));
vi.mock("./client", () => ({
  deleteIdentity: mocks.remove,
  checkIdentityDelete: mocks.check,
  grantIdentityPolicyBinding: mocks.grant,
  revokeIdentityPolicyBinding: mocks.revoke,
}));
let container: HTMLDivElement;
afterEach(async () => {
  await cleanupMounted();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

it("revokes an Identity-owned grant using its exact Identity and binding UIDs", async () => {
  mocks.revoke.mockResolvedValue(undefined);
  await render(identity("shared"));
  await act(async () => bindingsTab().click());
  expect(container.textContent).toContain("every client and workload using this Identity");
  const revoke = container.querySelector<HTMLButtonElement>('[aria-label="Revoke own-launch"]');
  if (!revoke) throw new Error("no revoke button");
  await act(async () => revoke.click());
  await vi.waitFor(() => expect(mocks.revoke).toHaveBeenCalledWith("uid-shared", "uid-own-launch"));
});

it("holds and reports only the binding being revoked while another one is revoked too", async () => {
  let refuse: (reason: Error) => void = () => undefined;
  mocks.revoke
    .mockImplementationOnce(
      () =>
        new Promise<void>((_, reject) => {
          refuse = reject;
        })
    )
    .mockResolvedValueOnce(undefined);
  const subject = identity("shared");
  await render(subject, [
    binding("first-grant", "shared", subject.identity!.uid),
    binding("second-grant", "shared", subject.identity!.uid),
  ]);
  await act(async () => bindingsTab().click());
  const first = revokeButton("first-grant");
  const second = revokeButton("second-grant");

  await act(async () => first.click());
  await vi.waitFor(() => expect(first.dataset.loading).toBe("true"));
  expect(second.disabled).toBe(false);
  await act(async () => second.click());
  await act(async () => refuse(new Error("Test revoke refused")));

  await vi.waitFor(() =>
    expect(first.closest("tr")?.querySelector('[role="alert"]')?.textContent).toBe("Test revoke refused")
  );
  expect(container.querySelectorAll('[role="alert"]')).toHaveLength(1);
  expect(second.dataset.loading).toBeUndefined();
  expect(mocks.revoke.mock.calls).toEqual([
    ["uid-shared", "uid-first-grant"],
    ["uid-shared", "uid-second-grant"],
  ]);
});

function tabs(): HTMLButtonElement[] {
  return [...container.querySelectorAll<HTMLButtonElement>('[role="tab"]')];
}
function bindingsTab(): HTMLButtonElement {
  const tab = tabs().find((item) => item.textContent?.startsWith("Bindings"));
  if (!tab) throw new Error("no Bindings tab");
  return tab;
}
function revokeButton(name: string): HTMLButtonElement {
  const found = container.querySelector<HTMLButtonElement>(`[aria-label="Revoke ${name}"]`);
  if (!found) throw new Error(`no revoke button for ${name}`);
  return found;
}

function identity(name: string, labels: Record<string, string> = {}): Identity {
  return create(IdentitySchema, {
    identity: { namespace: "fake-policies", name, uid: `uid-${name}` },
    labels,
    spec: { description: `Fake ${name}` },
  });
}
function binding(name: string, subject: string, ownerUid: string | null) {
  return create(PolicyBindingSchema, bindingFields(name, subject, ownerUid));
}
function bindingFields(name: string, subject: string, ownerUid: string | null) {
  return {
    identity: { namespace: "fake-policies", name, uid: `uid-${name}` },
    labels: ownerUid ? { [IDENTITY_UID_LABEL]: ownerUid } : undefined,
    spec: {
      subject: { selector: { case: "identity" as const, value: { uid: ownerUid ?? `uid-${subject}` } } },
      policySetRefs: [{ uid: "base-uid" }],
    },
  };
}
const onDeleted = vi.fn();
async function render(
  subject: Identity,
  bindings = [binding("own-launch", subject.identity!.name, subject.identity!.uid)],
  policy = { current: true, status: liveStream("Policy bindings") },
  sets: PolicySet[] = []
) {
  mocks.identities.mockReturnValue({ identities: [subject], current: true, status: liveStream("Identities") });
  mocks.resources.mockReturnValue({ resources: { bindings, sets }, ...policy });
  container = await renderWithMantine(
    <QueryClientProvider client={createAppQueryClient()}>
      <MemoryRouter>
        <IdentityPage name={subject.identity!.name} onBack={() => {}} onDeleted={onDeleted} />
      </MemoryRouter>
    </QueryClientProvider>
  );
}
function deleteButton(): HTMLButtonElement {
  const found = [...container.querySelectorAll("button")].find((item) => item.textContent === "Delete identity");
  if (!found) throw new Error("no Delete identity button");
  return found;
}
function confirmButton(): HTMLButtonElement {
  const found = [...document.querySelectorAll("button")].find((item) => item.textContent === "Delete");
  if (!found) throw new Error("no Delete confirm button");
  return found;
}
function referencing(): string[] {
  // The confirm modal renders its refusal in a portal outside the page container.
  return [...document.querySelectorAll("[aria-label='References to this identity'] li")].map(
    (item) => item.textContent ?? ""
  );
}

it("keeps the identity through a policy outage, marked Last seen, and holds its changes until it is current", async () => {
  const subject = identity("shared");
  await render(subject, undefined, { current: false, status: streamOutage("Policy bindings", "degraded") });
  expect(container.querySelector(".agentplane-last-seen")?.getAttribute("data-stale")).toBe("true");
  expect(deleteButton().disabled).toBe(true);
  await act(async () => bindingsTab().click());
  expect(container.querySelector<HTMLButtonElement>('[aria-label="Revoke own-launch"]')?.disabled).toBe(true);
});

function policySet(name: string, grants: MessageInitShape<typeof GrantSchema>[]): PolicySet {
  return create(PolicySetSchema, {
    identity: { namespace: "fake-policies", name, uid: `uid-${name}` },
    spec: { grants: grants.map((grant) => create(GrantSchema, grant)) },
  });
}

it("opens on the first kind of rule in force, merging a rule two sets hold into one row naming both", async () => {
  const subject = identity("shared");
  const shared = { permission: { case: "http" as const, value: { hosts: ["shared.test.example"] } } };
  const sets = [
    policySet("test-first", [shared, { permission: { case: "readStoragePoolInventory", value: {} } }]),
    policySet("test-second", [shared]),
  ];
  const fields = bindingFields("own-launch", "shared", subject.identity!.uid);
  const both = create(PolicyBindingSchema, {
    ...fields,
    spec: { ...fields.spec, policySetRefs: [{ uid: "uid-test-second" }, { uid: "uid-test-first" }] },
  });
  await render(subject, [both], undefined, sets);
  expect(tabs().map((tab) => [tab.textContent, tab.getAttribute("aria-selected")])).toEqual([
    ["Egress 1", "true"],
    ["Storage pools 1", "false"],
    ["Policy sets 2", "false"],
    ["Bindings 1", "false"],
  ]);
  const rows = [...container.querySelectorAll('[role="tabpanel"] .policy-set-rule')];
  expect(rows.map((row) => row.querySelector(".policy-set-rule-source")?.textContent)).toEqual([
    "test-first #0 · test-second #0",
  ]);
});

it("watches the bindings naming the identity, fenced by its UID", async () => {
  await render(identity("unreferenced-identity"));
  expect(mocks.resources).toHaveBeenCalledWith(
    { case: "identityUid", value: "uid-unreferenced-identity" },
    "uid-unreferenced-identity"
  );
});

it("deletes an identity the Policy Controller would accept, after confirmation", async () => {
  mocks.check.mockResolvedValue({ case: "allowed" });
  mocks.remove.mockResolvedValue({ case: "deleted" });
  const subject = identity("unreferenced-identity");
  await render(subject);
  await act(async () => deleteButton().click());
  expect(mocks.check).toHaveBeenCalledWith(subject);
  expect(mocks.remove).not.toHaveBeenCalled();
  await act(async () => confirmButton().click());
  expect(mocks.remove).toHaveBeenCalledWith(subject);
  expect(onDeleted).toHaveBeenCalled();
});

it.each([
  [
    "a referenced identity, naming the references",
    { case: "referenced", references: [{ kind: "WorkloadCredential", name: "fake-workloads/standing-agent" }] },
    ["WorkloadCredential fake-workloads/standing-agent"],
  ],
  ["a git-origin identity", { case: "failed", error: "Identity is managed by Flux" }, []],
])("withholds the confirm for %s when the dry run refuses", async (_, refusal, named) => {
  mocks.check.mockResolvedValue(refusal);
  await render(identity("refused-identity"));
  expect(deleteButton().disabled).toBe(false);
  await act(async () => deleteButton().click());
  expect(confirmButton().disabled).toBe(true);
  expect(referencing()).toEqual(named);
  expect(mocks.remove).not.toHaveBeenCalled();
});

it("names what the Policy Controller cites when it refuses a delete the dry run allowed", async () => {
  mocks.check.mockResolvedValue({ case: "allowed" });
  mocks.remove.mockResolvedValue({
    case: "referenced",
    references: [
      { kind: "PolicyBinding", name: "created-meanwhile" },
      { kind: "WorkloadCredential", name: "fake-workloads/standing-agent" },
    ],
  });
  await render(identity("unreferenced-identity"));
  await act(async () => deleteButton().click());
  await act(async () => confirmButton().click());
  expect(onDeleted).not.toHaveBeenCalled();
  expect(referencing()).toEqual([
    "PolicyBinding created-meanwhile",
    "WorkloadCredential fake-workloads/standing-agent",
  ]);
});
