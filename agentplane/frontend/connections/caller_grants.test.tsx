// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { MantineProvider, Modal } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { IdentitySchema } from "../../proto/identity_pb";
import { PolicyBindingSchema, PolicySetSchema } from "../../policy/api/policy_service_pb";
import { liveStream, streamOutage } from "../testing/stream_status";
import { CallerGrants } from "./caller_grants";

const watch = vi.hoisted(() => vi.fn());
vi.mock("../policy/watch", () => ({ usePolicyResources: watch }));
vi.mock("../egress/credential_watch", () => ({ useCredentialMetadata: () => null }));
let root: ReturnType<typeof createRoot>;
let container: HTMLDivElement;
const identity = create(IdentitySchema, { name: "caller", uid: "caller-uid" });
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
});
async function render(onModalClose?: () => void): Promise<void> {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () =>
    root.render(
      <MantineProvider env="test" defaultColorScheme="auto">
        <MemoryRouter>
          {onModalClose ? (
            <Modal.Stack>
              <Modal stackId="settings" opened onClose={onModalClose} title="Settings">
                <CallerGrants identity={identity} />
              </Modal>
            </Modal.Stack>
          ) : (
            <CallerGrants identity={identity} />
          )}
        </MemoryRouter>
      </MantineProvider>
    )
  );
}
it("watches the selected subject and displays empty grants without mutation controls", async () => {
  watch.mockReturnValue({
    resources: { bindings: [], sets: [] },
    current: true,
    status: liveStream("Policy bindings"),
  });
  await render();
  expect(watch).toHaveBeenCalledWith({ case: "identityUid", value: identity.uid }, identity.uid);
  expect(container.textContent).toContain("No binding names this identity");
  expect(container.textContent).not.toContain("Revoke");
});
it("shows missing referenced sets", async () => {
  const binding = create(PolicyBindingSchema, {
    identity: { namespace: "policies", name: "grant", uid: "1" },
    subjectIdentityUid: "caller-uid",
    spec: {
      subject: { selector: { case: "identity", value: { name: "caller", uid: "caller-uid" } } },
      policySetRefs: [{ uid: "removed-uid" }],
    },
  });
  watch.mockReturnValue({
    resources: { bindings: [binding], sets: [] },
    current: true,
    status: liveStream("Policy bindings"),
  });
  await render();
  expect(container.textContent).toContain("grant");
  expect(container.textContent).toContain("removed-uid · missing");
  expect(container.querySelector('[aria-label="Binding has issues"]')).not.toBeNull();
});
it("waits for the grants, named for their watch, while the watch fails", async () => {
  watch.mockReturnValue({ resources: null, current: false, status: streamOutage("Policy bindings", "degraded") });
  await render();
  expect(container.querySelector('[role="status"][aria-busy="true"]')?.getAttribute("aria-label")).toBe(
    "Waiting for Policy bindings"
  );
  expect(container.textContent).not.toContain("No binding names");
});

it("closes policy set details before Settings when Escape is pressed", async () => {
  const policySet = create(PolicySetSchema, {
    identity: { name: "shared", uid: "set-1" },
    generation: 1n,
    spec: { grants: [{ permission: { case: "http", value: { hosts: ["shared.example.org"] } } }] },
  });
  const binding = create(PolicyBindingSchema, {
    identity: { namespace: "policies", name: "grant", uid: "1" },
    subjectIdentityUid: "caller-uid",
    spec: {
      subject: { selector: { case: "identity", value: { name: "caller", uid: "caller-uid" } } },
      policySetRefs: [{ uid: "set-1" }],
    },
    egressDiagnostics: {
      resolvedSets: [{ identity: policySet.identity, generation: 1n, ruleIndices: [0] }],
    },
  });
  const onModalClose = vi.fn();
  watch.mockReturnValue({
    resources: { bindings: [binding], sets: [policySet] },
    current: true,
    status: liveStream("Policy bindings"),
  });
  await render(onModalClose);
  const button = [...document.body.querySelectorAll("button")].find((candidate) => candidate.textContent === "shared");
  if (!button) throw new Error("Missing PolicySet button");
  await act(async () => button.click());
  expect(document.body.textContent).toContain("shared.example.org");
  await act(async () => {
    document
      .querySelector('[aria-label="Close policy set details"]')
      ?.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
  });
  expect(document.body.querySelector('[aria-label="Close policy set details"]')).toBeNull();
  expect(onModalClose).not.toHaveBeenCalled();
  expect(document.body.querySelector('[role="dialog"]')).not.toBeNull();
});
