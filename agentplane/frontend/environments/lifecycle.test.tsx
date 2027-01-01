// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { MantineProvider } from "@mantine/core";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { beforeEach, expect, it, vi } from "vitest";

import { EnvironmentDescriptorSchema, VolumeSchema } from "../../controlplane/environments/api/environment_service_pb";
import { IdentitySchema } from "../../policy/api/policy_service_pb";
import {
  SessionSchema,
  SessionStatus_Admission as Admission,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { createAppQueryClient } from "../transport/query";
import { ConfirmDelete } from "./lifecycle";

const mocks = vi.hoisted(() => ({
  inventory: null as unknown,
  identities: null as unknown,
  policy: null as unknown,
  volumes: [] as import("../../controlplane/environments/api/environment_service_pb").Volume[],
  sessions: vi.fn(),
  checkIdentityDelete: vi.fn(),
  deleteIdentity: vi.fn(),
  deleteEnvironment: vi.fn(),
}));
vi.mock("./live", () => ({
  useRequiredEnvironmentsLive: () => mocks.inventory,
  useVolumeInventory: () => ({ items: mocks.volumes, current: true }),
  environmentInventoryFresh: (live: { stream: { standing: string }; health: { healthy: boolean } }) =>
    live.stream.standing === "current" && live.health.healthy,
}));
vi.mock("../policy/watch", () => ({
  useIdentities: () => ({ identities: mocks.identities, current: true }),
  usePolicyResources: () => ({ resources: mocks.policy, current: true }),
}));
vi.mock("../identities/client", () => ({
  checkIdentityDelete: mocks.checkIdentityDelete,
  deleteIdentity: mocks.deleteIdentity,
}));
vi.mock("../sessions/dispatcher_client", () => ({ listIdentitySessions: mocks.sessions }));
vi.mock("./client", () => ({ deleteEnvironment: mocks.deleteEnvironment }));

beforeEach(() => {
  vi.clearAllMocks();
  mocks.volumes = [];
});

async function mountConfirmation(identityUid: string | undefined) {
  const target = { name: "environment", uid: "environment-uid" };
  const environment = create(EnvironmentDescriptorSchema, { ...target, identityUid });
  mocks.inventory = {
    snapshot: [environment],
    health: { healthy: true, failing: {} },
    stream: { standing: "current", connection: { phase: "live", since: 0 } },
  };
  mocks.identities = [create(IdentitySchema, { identity: { namespace: "tools", name: "reader", uid: "reader-uid" } })];
  mocks.policy = { bindings: [], sets: [] };
  mocks.sessions.mockResolvedValue([]);
  mocks.deleteEnvironment.mockResolvedValue(undefined);
  mocks.checkIdentityDelete.mockResolvedValue({ case: "allowed" });
  mocks.deleteIdentity.mockResolvedValue({ case: "deleted" });
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  const onDeleted = vi.fn();
  const queryClient = createAppQueryClient();
  const render = async () =>
    act(async () =>
      root.render(
        <QueryClientProvider client={queryClient}>
          <MantineProvider defaultColorScheme="auto">
            <MemoryRouter>
              <ConfirmDelete target={target} identityUid={identityUid} onCancel={vi.fn()} onDeleted={onDeleted} />
            </MemoryRouter>
          </MantineProvider>
        </QueryClientProvider>
      )
    );
  await render();
  // Null for an Environment without an Identity, which offers no cleanup.
  const checkbox = document.querySelector<HTMLInputElement>('input[type="checkbox"]');
  const button = (label: string): HTMLButtonElement => {
    const found = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
      (item) => item.textContent === label
    );
    if (!found) throw new Error(`Missing ${label} button`);
    return found;
  };
  const unmount = async () => {
    await act(async () => root.unmount());
    container.remove();
  };
  // A change's end reaches the dialog on react-query's next notification tick, after `act` has returned: until then
  // the dialog still holds its controls.
  const settled = () =>
    vi.waitFor(() => expect(document.querySelector('[role="dialog"] button[data-loading]')).toBeNull());
  return { target, environment, render, checkbox, button, onDeleted, unmount, settled };
}

it("waits for Environment removal and rechecks references before retrying identity deletion", async () => {
  const { target, render, checkbox, button, onDeleted, unmount, settled } = await mountConfirmation("reader-uid");
  expect(checkbox!.disabled).toBe(false);
  await act(async () => checkbox!.click());
  await act(async () => button("Delete").click());
  expect(mocks.deleteEnvironment).toHaveBeenCalledWith(target);
  expect(mocks.checkIdentityDelete).not.toHaveBeenCalled();
  expect(mocks.deleteIdentity).not.toHaveBeenCalled();
  expect(document.body.textContent).toContain("Environment deletion has not completed in inventory");
  mocks.inventory = { ...(mocks.inventory as object), snapshot: [] };
  await render();
  await settled();
  mocks.checkIdentityDelete.mockResolvedValueOnce({
    case: "referenced",
    references: [{ kind: "Connection", name: "local-test-connection" }],
  });
  await act(async () => button("Retry identity deletion").click());
  expect(mocks.deleteIdentity).not.toHaveBeenCalled();
  expect(document.body.textContent).toContain("Connection local-test-connection");
  await settled();
  await act(async () => button("Retry identity deletion").click());
  const identity = create(IdentitySchema, { identity: { namespace: "tools", name: "reader", uid: "reader-uid" } });
  expect(mocks.checkIdentityDelete).toHaveBeenNthCalledWith(2, identity);
  expect(mocks.deleteIdentity).toHaveBeenCalledExactlyOnceWith(identity);
  expect(onDeleted).toHaveBeenCalledTimes(1);
  await unmount();
});

it.each([
  { identityUid: "former-reader-uid", cleanup: "disabled" },
  { identityUid: undefined, cleanup: "absent" },
])(
  "leaves Environment-only deletion available when its binding UID is $identityUid",
  async ({ identityUid, cleanup }) => {
    const { target, checkbox, button, onDeleted, unmount } = await mountConfirmation(identityUid);
    expect(checkbox === null ? "absent" : checkbox.disabled ? "disabled" : "enabled").toBe(cleanup);
    await act(async () => button("Delete").click());
    expect(mocks.deleteEnvironment).toHaveBeenCalledWith(target);
    expect(mocks.checkIdentityDelete).not.toHaveBeenCalled();
    expect(mocks.deleteIdentity).not.toHaveBeenCalled();
    expect(onDeleted).toHaveBeenCalledTimes(1);
    await unmount();
  }
);

it("rechecks the Environment's binding UID after the Session inventory returns", async () => {
  const { target, environment, render, checkbox, button, unmount, settled } = await mountConfirmation("reader-uid");
  await act(async () => checkbox!.click());
  let finishListing!: () => void;
  mocks.sessions.mockReturnValueOnce(
    new Promise((resolve) => {
      finishListing = () => resolve([]);
    })
  );
  await act(async () => button("Delete").click());
  environment.identityUid = "rebound-reader-uid";
  await render();
  await act(async () => finishListing());
  expect(document.body.textContent).toContain("The selected Environment or its identity changed");
  expect(mocks.deleteEnvironment).not.toHaveBeenCalled();
  expect(mocks.deleteIdentity).not.toHaveBeenCalled();
  await settled();
  await act(async () => checkbox!.click());
  await act(async () => button("Delete").click());
  expect(mocks.deleteEnvironment).toHaveBeenCalledWith(target);
  expect(mocks.deleteIdentity).not.toHaveBeenCalled();
  await unmount();
});

const environment = { name: "environment", uid: "environment-uid" };
const hosted = create(SessionSchema, {
  sessionId: "hosted",
  placement: { kind: { case: "environmentHosted", value: { environmentUid: environment.uid } } },
  status: { admission: Admission.OPEN },
});
const central = create(SessionSchema, {
  sessionId: "central",
  placement: { kind: { case: "centralSamplerV1", value: { executorEnvironmentUid: environment.uid } } },
  status: { admission: Admission.OPEN },
});

it("links to both kinds of open Session even without a verified Identity", async () => {
  mocks.sessions.mockResolvedValueOnce([hosted, central]);
  const { button, unmount } = await mountConfirmation(undefined);
  expect(button("Delete").disabled).toBe(true);
  for (const id of ["hosted", "central"]) {
    expect(document.querySelector(`[role="dialog"] a[href="/sessions/${id}"]`)?.textContent).toBe(id);
  }
  await unmount();
});

it("ignores closed Sessions and a different incarnation, but catches a late attachment", async () => {
  mocks.sessions.mockResolvedValueOnce([
    create(SessionSchema, {
      sessionId: hosted.sessionId,
      placement: hosted.placement,
      status: { admission: Admission.CLOSED },
    }),
    create(SessionSchema, {
      sessionId: central.sessionId,
      status: central.status,
      placement: {
        kind: { case: "centralSamplerV1", value: { executorEnvironmentUid: "other" } },
      },
    }),
  ]);
  const { button, unmount } = await mountConfirmation("reader-uid");
  expect(button("Delete").disabled).toBe(false);
  mocks.sessions.mockResolvedValueOnce([central]);
  await act(async () => button("Delete").click());
  expect(mocks.deleteEnvironment).not.toHaveBeenCalled();
  expect(button("Delete").disabled).toBe(true);
  expect(document.body.textContent).toContain("central");
  await unmount();
});

it("blocks deletion if the Session inventory fails", async () => {
  mocks.sessions.mockRejectedValueOnce(new Error("inventory unavailable"));
  const { button, unmount } = await mountConfirmation(undefined);
  expect(button("Delete").disabled).toBe(true);
  expect(document.body.textContent).toContain("inventory unavailable");
  await unmount();
});

it("names what Delete and identity cleanup wait for until the Sessions are listed", async () => {
  let finishListing!: () => void;
  mocks.sessions.mockReturnValueOnce(
    new Promise((resolve) => {
      finishListing = () => resolve([]);
    })
  );
  const { checkbox, button, unmount } = await mountConfirmation("reader-uid");
  const waits = () =>
    [...document.querySelectorAll('[role="dialog"] [role="status"]')].map((status) =>
      status.getAttribute("aria-label")
    );
  expect(waits()).toEqual(["Waiting for Sessions", "Waiting for Sessions"]);
  expect(button("Delete").disabled).toBe(true);
  expect(checkbox!.disabled).toBe(true);
  await act(async () => finishListing());
  expect(waits()).toEqual([]);
  expect(button("Delete").disabled).toBe(false);
  expect(checkbox!.disabled).toBe(false);
  await unmount();
});

it("links the first three exact attached retained Volumes and counts the rest", async () => {
  mocks.volumes = [
    ...["local-volume-a", "local-volume-b", "local-volume-c", "local-volume-d"].map((uid) =>
      create(VolumeSchema, { uid, environmentUid: "environment-uid" })
    ),
    create(VolumeSchema, { uid: "local-volume-other", environmentUid: "replaced-environment-uid" }),
  ];
  const { unmount } = await mountConfirmation("reader-uid");
  const links = [...document.querySelectorAll<HTMLAnchorElement>('[role="dialog"] a[href^="/volumes?volume="]')];
  expect(links.map((link) => new URL(link.href).searchParams.get("volume"))).toEqual([
    "local-volume-a",
    "local-volume-b",
    "local-volume-c",
  ]);
  expect(document.body.textContent).toContain("+1 more");
  await unmount();
});
