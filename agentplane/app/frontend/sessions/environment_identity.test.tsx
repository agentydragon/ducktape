// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import type { JSX } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, type Mounted, mountWithMantine } from "../../../../util/frontend/testing/react";
import {
  IdentitySchema,
  PolicyBindingSchema,
  PolicySetSchema,
  type Identity,
  type PolicyBinding,
} from "../../../policy/v1/policy_service_pb";
import { EnvironmentIdentity } from "./environment_identity";

const mocks = vi.hoisted(() => ({ identities: vi.fn(), resources: vi.fn() }));
vi.mock("../policy/watch", () => ({ useIdentities: mocks.identities, usePolicyResources: mocks.resources }));

let mounted: Mounted;
let container: HTMLDivElement;
afterEach(async () => {
  await cleanupMounted();
  vi.clearAllMocks();
});

function identity(name: string): Identity {
  return create(IdentitySchema, {
    identity: { namespace: "fake-policies", name, uid: `uid-${name}` },
    spec: { description: `Fake ${name}` },
  });
}

function binding(name: string, subject: string): PolicyBinding {
  return create(PolicyBindingSchema, {
    identity: { namespace: "fake-policies", name, uid: `uid-${name}` },
    subjectIdentityUid: `uid-${subject}`,
    spec: {
      subject: { identity: { name: subject, uid: `uid-${subject}` } },
      policySetRefs: [{ name: "fake-base", uid: "fake-base-uid" }],
    },
  });
}

function view(identityName: string | null | undefined): JSX.Element {
  return (
    <MemoryRouter>
      <EnvironmentIdentity
        identityName={identityName}
        identityUid={identityName ? `uid-${identityName}` : identityName}
      />
    </MemoryRouter>
  );
}

async function render(identityName: string | null | undefined): Promise<void> {
  mounted = await mountWithMantine(view(identityName));
  container = mounted.container;
}

it("distinguishes an unavailable environment from one without an identity", async () => {
  mocks.identities.mockReturnValue({ identities: null, error: null });
  mocks.resources.mockReturnValue({ resources: null, error: null });
  await render(undefined);
  expect(container.textContent).toContain("Loading environment identity…");
  expect(mocks.identities).not.toHaveBeenCalled();
  expect(mocks.resources).not.toHaveBeenCalled();

  await mounted.rerender(view(null));
  expect(container.textContent).toContain("No identity is assigned to this environment.");
  expect(mocks.identities).not.toHaveBeenCalled();
});

it("shows an identity-watch failure instead of treating it as no identity", async () => {
  mocks.identities.mockReturnValue({ identities: null, error: "fake watch failure" });
  mocks.resources.mockReturnValue({ resources: null, error: null });
  await render("fake-agent");
  expect(container.textContent).toContain("Could not load the environment identity");
  expect(container.textContent).toContain("fake watch failure");
});

it("keeps an incomplete identity snapshot in a loading state", async () => {
  mocks.identities.mockReturnValue({ identities: null, error: null });
  mocks.resources.mockReturnValue({ resources: null, error: null });
  await render("fake-agent");
  expect(container.textContent).toContain("Loading identity fake-agent…");
});

it("reports an environment reference whose identity is missing", async () => {
  mocks.identities.mockReturnValue({ identities: [], error: null });
  mocks.resources.mockReturnValue({ resources: null, error: null });
  await render("deleted-agent");
  expect(container.textContent).toContain("Environment identity is missing");
  expect(container.textContent).toContain("Identity deleted-agent is no longer available.");
  expect(mocks.resources).toHaveBeenCalledWith(
    { case: "identityUid", value: "uid-deleted-agent" },
    "uid-deleted-agent"
  );
});

it("shows the identity's watched policy sets and links to full bindings", async () => {
  const subject = identity("fake-agent");
  const grants = [binding("fake-agent-base", "fake-agent")];
  mocks.identities.mockReturnValue({ identities: [subject], error: null });
  mocks.resources.mockReturnValue({
    resources: {
      bindings: grants,
      sets: [create(PolicySetSchema, { identity: { name: "fake-base", uid: "fake-base-uid" } })],
    },
    error: null,
  });
  await render("fake-agent");
  expect(mocks.resources).toHaveBeenCalledWith({ case: "identityUid", value: "uid-fake-agent" }, "uid-fake-agent");
  expect(container.textContent).toContain("Fake fake-agent");
  const summary = container.querySelector('ul[aria-label="Effective policy sets"]');
  expect(summary?.textContent).toContain("fake-base");
  expect(summary?.querySelector("time")).toBeNull();
  expect(container.textContent).not.toContain("fake-agent-base");
  expect(container.querySelector("a")?.getAttribute("href")).toBe("/identities/fake-agent?tab=bindings");
});

it("keeps an incomplete binding snapshot in a loading state", async () => {
  mocks.identities.mockReturnValue({ identities: [identity("fake-agent")], error: null });
  mocks.resources.mockReturnValue({ resources: null, error: null });
  await render("fake-agent");
  expect(container.textContent).toContain("Loading bindings for fake-agent…");
});

it("keeps a policy-watch failure visible and separates it from loading", async () => {
  const subject = identity("fake-agent");
  mocks.identities.mockReturnValue({ identities: [subject], error: null });
  mocks.resources.mockReturnValue({ resources: null, error: "fake binding failure" });
  await render("fake-agent");
  expect(container.textContent).toContain("Could not load identity bindings");
  expect(container.textContent).toContain("fake binding failure");
});
