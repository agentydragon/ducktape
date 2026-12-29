// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import type { JSX } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, type Mounted, mountWithMantine } from "../../../util/frontend/testing/react";
import {
  IdentitySchema,
  PolicyBindingSchema,
  PolicySetSchema,
  type Identity,
  type PolicyBinding,
} from "../../policy/api/policy_service_pb";
import { ReferenceDirectoryProvider } from "../references/directory";
import { liveStream, streamOutage } from "../testing/stream_status";
import { EnvironmentIdentity } from "./environment_identity";

const mocks = vi.hoisted(() => ({ identities: vi.fn(), resources: vi.fn() }));
vi.mock("../policy/watch", () => ({
  useIdentities: mocks.identities,
  useIdentitiesWhile: (watching: boolean) => (watching ? mocks.identities() : { identities: null, status: null }),
  usePolicyResources: mocks.resources,
}));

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
    spec: {
      subject: { selector: { case: "identity", value: { name: subject, uid: `uid-${subject}` } } },
      policySetRefs: [{ uid: "fake-base-uid" }],
    },
  });
}

// Fake Identities have UID `uid-<name>`; null and undefined pass through.
function view(subjectName: string | null | undefined): JSX.Element {
  return (
    <MemoryRouter>
      <ReferenceDirectoryProvider>
        <EnvironmentIdentity
          identityUid={subjectName ? `uid-${subjectName}` : subjectName}
          environmentStream={liveStream("Environments")}
        />
      </ReferenceDirectoryProvider>
    </MemoryRouter>
  );
}

async function render(subjectName: string | null | undefined): Promise<void> {
  mounted = await mountWithMantine(view(subjectName));
  container = mounted.container;
}

function waitingFor(): string | null | undefined {
  return container.querySelector('[role="status"][aria-busy="true"]')?.getAttribute("aria-label");
}

const IDENTITIES = liveStream("Identities");
const BINDINGS = liveStream("Policy bindings");

it("distinguishes an unavailable environment from one without an identity", async () => {
  mocks.identities.mockReturnValue({ identities: null, current: false, status: IDENTITIES });
  mocks.resources.mockReturnValue({ resources: null, current: false, status: BINDINGS });
  await render(undefined);
  expect(waitingFor()).toBe("Waiting for Environments");
  expect(mocks.identities).not.toHaveBeenCalled();
  expect(mocks.resources).not.toHaveBeenCalled();

  await mounted.rerender(view(null));
  expect(container.textContent).toContain("No identity is assigned to this environment.");
  expect(mocks.identities).not.toHaveBeenCalled();
});

it("waits for the identity watch, named for it, rather than treating a failing one as no identity", async () => {
  mocks.identities.mockReturnValue({
    identities: null,
    current: false,
    status: streamOutage("Identities", "degraded"),
  });
  await render("fake-agent");
  expect(waitingFor()).toBe("Waiting for Identities");
  expect(container.textContent).not.toContain("No identity");
  expect(container.textContent).not.toContain("missing");
});

it("reports an environment reference whose identity is missing", async () => {
  mocks.identities.mockReturnValue({ identities: [], current: true, status: IDENTITIES });
  mocks.resources.mockReturnValue({ resources: null, current: false, status: BINDINGS });
  await render("deleted-agent");
  expect(container.textContent).toContain("Environment identity is missing");
  expect(container.querySelector('[title="Identity uid-deleted-agent no longer exists"]')).not.toBeNull();
  expect(mocks.resources).toHaveBeenCalledWith(
    { case: "identityUid", value: "uid-deleted-agent" },
    "uid-deleted-agent"
  );
});

it("shows the identity's watched policy sets and links to full bindings", async () => {
  const subject = identity("fake-agent");
  const grants = [binding("fake-agent-base", "fake-agent")];
  mocks.identities.mockReturnValue({ identities: [subject], current: true, status: IDENTITIES });
  mocks.resources.mockReturnValue({
    resources: {
      bindings: grants,
      sets: [create(PolicySetSchema, { identity: { name: "fake-base", uid: "fake-base-uid" } })],
    },
    current: true,
    status: BINDINGS,
  });
  await render("fake-agent");
  expect(mocks.resources).toHaveBeenCalledWith({ case: "identityUid", value: "uid-fake-agent" }, "uid-fake-agent");
  expect(container.textContent).toContain("Fake fake-agent");
  const summary = container.querySelector('ul[aria-label="Effective policy sets"]');
  expect(summary?.textContent).toContain("fake-base");
  expect(summary?.querySelector("time")).toBeNull();
  expect(container.textContent).not.toContain("fake-agent-base");
  const links = new Map(
    [...container.querySelectorAll("a")].map((link) => [link.textContent, link.getAttribute("href")])
  );
  expect(links.get("fake-agent")).toBe("/identities/fake-agent");
  expect(links.get("View full bindings")).toBe("/identities/fake-agent?tab=bindings");
});

it("waits for the identity's bindings, named for their watch, while it fails", async () => {
  mocks.identities.mockReturnValue({ identities: [identity("fake-agent")], current: true, status: IDENTITIES });
  mocks.resources.mockReturnValue({
    resources: null,
    current: false,
    status: streamOutage("Policy bindings", "stale"),
  });
  await render("fake-agent");
  expect(waitingFor()).toBe("Waiting for Policy bindings");
  expect(container.querySelector('ul[aria-label="Effective policy sets"]')).toBeNull();
});

it("keeps the identity's policy sets through an outage, marked Last seen", async () => {
  mocks.identities.mockReturnValue({ identities: [identity("fake-agent")], current: true, status: IDENTITIES });
  mocks.resources.mockReturnValue({
    resources: {
      bindings: [binding("fake-agent-base", "fake-agent")],
      sets: [create(PolicySetSchema, { identity: { name: "fake-base", uid: "fake-base-uid" } })],
    },
    current: false,
    status: streamOutage("Policy bindings", "degraded"),
  });
  await render("fake-agent");
  expect(container.querySelector('ul[aria-label="Effective policy sets"]')?.textContent).toContain("fake-base");
  expect(container.querySelector(".agentplane-last-seen")?.getAttribute("data-stale")).toBe("true");
});
