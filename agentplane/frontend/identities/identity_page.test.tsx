// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../../util/frontend/testing/react";
import { IdentitySchema, PolicyBindingSchema, type Identity } from "../../policy/api/policy_service_pb";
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
  revokeSandbox: vi.fn(),
}));
vi.mock("../sandboxes/live", () => ({
  useRequiredSandboxesLive: () => ({ snapshot: [] }),
  sandboxInventoryFresh: () => true,
}));
vi.mock("../policy/watch", () => ({ useIdentities: mocks.identities, usePolicyResources: mocks.resources }));
vi.mock("../egress/credential_watch", () => ({ useCredentialMetadata: () => new Map() }));
vi.mock("./client", () => ({
  deleteIdentity: mocks.remove,
  checkIdentityDelete: mocks.check,
  grantIdentityPolicyBinding: mocks.grant,
  revokeIdentityPolicyBinding: mocks.revoke,
  revokeSandboxPolicyBinding: mocks.revokeSandbox,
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
  const tab = [...container.querySelectorAll("button")].find((item) => item.textContent === "Bindings");
  if (!tab) throw new Error("no Bindings tab");
  await act(async () => tab.click());
  expect(container.textContent).toContain("every client and workload using this Identity");
  const revoke = container.querySelector<HTMLButtonElement>('[aria-label="Revoke own-launch"]');
  if (!revoke) throw new Error("no revoke button");
  await act(async () => revoke.click());
  await vi.waitFor(() => expect(mocks.revoke).toHaveBeenCalledWith("uid-shared", "uid-own-launch"));
});

it("uses Environment ownership before the Identity label and withholds controller grants", async () => {
  mocks.revokeSandbox.mockResolvedValue(undefined);
  const subject = identity("shared");
  const owned = (name: string, controllerManaged: boolean) =>
    create(PolicyBindingSchema, {
      ...bindingFields(name, "shared", subject.identity!.uid),
      environmentOwner: { uid: "environment-uid", controllerManaged },
    });
  const legacy = create(PolicyBindingSchema, {
    ...bindingFields("legacy", "shared", subject.identity!.uid),
    ownerReferences: [
      { kind: "Sandbox", apiVersion: "agentplane.allegedly.works/v1alpha1", name: "worker", uid: "old-uid" },
    ],
  });
  await render(subject, [owned("grant", false), owned("managed", true), legacy]);
  await act(async () => bindingsTab().click());
  expect(container.textContent).toContain("Sandbox grant");
  expect(container.textContent).toContain("Sandbox-owned: worker");
  expect(container.querySelector('[aria-label="Revoke managed"]')).toBeNull();
  await act(async () => revokeButton("grant").click());
  await act(async () => revokeButton("legacy").click());
  await vi.waitFor(() =>
    expect(mocks.revokeSandbox.mock.calls).toEqual([
      ["environment-uid", "uid-grant"],
      ["old-uid", "uid-legacy"],
    ])
  );
  expect(mocks.revoke).not.toHaveBeenCalled();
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

function bindingsTab(): HTMLButtonElement {
  const tab = [...container.querySelectorAll("button")].find((item) => item.textContent === "Bindings");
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
    subjectIdentityUid: ownerUid ?? `uid-${subject}`,
    labels: ownerUid ? { [IDENTITY_UID_LABEL]: ownerUid } : undefined,
    spec: {
      subject: { identity: { name: subject, uid: ownerUid ?? `uid-${subject}` } },
      policySetRefs: [{ uid: "base-uid" }],
    },
  };
}
const onDeleted = vi.fn();
async function render(
  subject: Identity,
  bindings = [binding("own-launch", subject.identity!.name, subject.identity!.uid)],
  policy = { current: true, status: liveStream("Policy bindings") }
) {
  mocks.identities.mockReturnValue({ identities: [subject], current: true, status: liveStream("Identities") });
  mocks.resources.mockReturnValue({ resources: { bindings, sets: [] }, ...policy });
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
  const tab = [...container.querySelectorAll("button")].find((item) => item.textContent === "Bindings");
  if (!tab) throw new Error("no Bindings tab");
  await act(async () => tab.click());
  expect(container.querySelector<HTMLButtonElement>('[aria-label="Revoke own-launch"]')?.disabled).toBe(true);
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
