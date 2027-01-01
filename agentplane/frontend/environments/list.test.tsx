// @vitest-environment happy-dom
import { VolumeLayout, VolumePurpose } from "../../proto/volume_pb";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../../util/frontend/testing/react";
import { createAppQueryClient } from "../transport/query";
import * as sessionsLive from "../sessions/live";
import {
  SessionSchema,
  SessionStatus_Admission,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import * as environmentClient from "./client";
import * as appConfigClient from "../app_config/client";
import { GetEnvironmentFormResponseSchema, ListEnvironmentPresetsResponseSchema } from "../../app/api/app_service_pb";
import {
  NewEnvironmentDefaultsSchema,
  EnvironmentPresetSchema,
  type NewEnvironmentDefaults,
} from "../../app/public_config_pb";
import { Harness } from "../../proto/session_pb";
import { nextWarnings } from "./resources";
import { EnvironmentList } from "./list";
import { VolumesPage } from "./volumes";
import { ReferenceDirectoryProvider } from "../references/directory";
import { EnvironmentsLiveProvider } from "./live";
import { deletable, SuspendResume } from "./lifecycle";
import { environmentSummary } from "./environment_status";
import { clone, create } from "@bufbuild/protobuf";
import { DurationSchema } from "@bufbuild/protobuf/wkt";
import { readyEnvironment, testEnvironment } from "./testing/environment";
import {
  EnvironmentService,
  KubernetesVolumeBackingSchema,
  KubernetesVolumeState as State,
  VolumeSchema,
  type StoragePool,
  StoragePoolSchema,
  type Volume,
  EnvironmentResourceSummarySchema,
  ResourceStatus,
  EnvironmentPhase,
  EnvironmentDescriptorSchema,
  OperatingMode,
  type EnvironmentDescriptor,
  type CreateEnvironmentRequest,
} from "../../controlplane/environments/api/environment_service_pb";
import type { EnvironmentRef } from "./client";

import { PolicyService } from "../../policy/api/policy_service_pb";
import { rpcFetch } from "../testing/connect_fetch";
import { rpcWatchRoute } from "../testing/rpc_watch";
import { liveStream } from "../testing/stream_status";

const liveEnvironmentData: { opening: { environments: EnvironmentDescriptor[] } | null } = {
  opening: { environments: [] },
};

afterEach(async () => {
  await cleanupMounted();
  liveEnvironmentData.opening = { environments: [] };
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const CREATED = {
  namespace: "agentplane-test",
  name: "test-created-environment",
  uid: "00000000-0000-4000-8000-000000000001",
};
const CREATED_INVENTORY = testEnvironment(CREATED.name, CREATED.uid);
CREATED_INVENTORY.observedState!.operatingMode = OperatingMode.RUNNING;
CREATED_INVENTORY.observedState!.phase = EnvironmentPhase.CREATING;

// The Identity a stand-in launch creates; render it among the Identities when a retry needs it to exist.
const LAUNCHED_IDENTITY = "test-launched-identity";
// The existing Identity test-group-preset acts as. Retained Volumes a launch reuses belong to it.
const GROUP_IDENTITY = "test-group";

/** Stands in for `launchEnvironment`: it creates LAUNCHED_IDENTITY, allocates its Volumes, then gives `outcome`. */
function launchedAs(outcome: () => Promise<EnvironmentRef> = async () => CREATED) {
  return async (
    _request: CreateEnvironmentRequest,
    _identityName: string,
    _policySets: string[],
    allocate: ((identityUid: string) => Promise<void>) | null
  ) => {
    await allocate?.(LAUNCHED_IDENTITY);
    return outcome();
  };
}

// What the app serves when its configuration leaves the new-Environment defaults unset.
const UNSET_DEFAULTS: NewEnvironmentDefaults = create(NewEnvironmentDefaultsSchema);

const TEST_RESOURCES = {
  requests: { cpu: "250m", memory: "1Gi", ephemeralStorage: "2Gi" },
  limits: { cpu: "2", memory: "8Gi" },
};

function testPools(): StoragePool[] {
  return [
    create(StoragePoolSchema, { name: "durable", uid: "pool-a" }),
    create(StoragePoolSchema, { name: "fast", uid: "pool-b" }),
  ];
}

/** The parts of a create request's spec these tests choose. */
function specMatching(workspace: string, store: string) {
  return {
    spec: {
      workspace: { source: { case: "volumeUid", value: workspace } },
      harnessStoreUid: store,
      backend: { case: "kubernetesPod" },
    },
  };
}

/** The launch form with a preset picked, its Pod resources and Volumes still collapsed. */
async function renderCollapsed(
  newEnvironmentDefaults: NewEnvironmentDefaults = UNSET_DEFAULTS,
  identityNames: string[] = [],
  initialVolumes: Volume[] = [],
  pools: StoragePool[] = testPools(),
  initialPreset = "test-preset"
) {
  const volumes = rpcWatchRoute(EnvironmentService.method.watchVolumes, (watch) => {
    for (const value of initialVolumes) watch.send({ frame: { case: "upsert", value } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const assignments = rpcWatchRoute(EnvironmentService.method.watchRuntimeAssignments, (watch) =>
    watch.send({ frame: { case: "caughtUp", value: {} } })
  );
  const identities = rpcWatchRoute(PolicyService.method.watchIdentities, (watch) => {
    for (const name of identityNames)
      watch.send({ frame: { case: "upsert", value: { identity: { name, uid: name } } } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const bindings = rpcWatchRoute(PolicyService.method.watchPolicyBindings, (watch) => {
    watch.send({
      frame: {
        case: "upsert",
        value: { identity: { uid: "binding", name: "existing-binding" }, spec: { policySetRefs: [{ uid: "reader" }] } },
      },
    });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const sets = rpcWatchRoute(PolicyService.method.watchPolicySets, (watch) => {
    watch.send({ frame: { case: "upsert", value: { identity: { uid: "reader", name: "existing-reader" } } } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  const inventory = rpcWatchRoute(EnvironmentService.method.watchEnvironments, (watch) => {
    if (!liveEnvironmentData.opening) return;
    for (const value of liveEnvironmentData.opening.environments) watch.send({ frame: { case: "upsert", value } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  vi.stubGlobal(
    "fetch",
    rpcFetch([bindings.route, sets.route, identities.route, inventory.route, assignments.route, volumes.route])
  );
  const onOpen = vi.fn();
  const preset = create(EnvironmentPresetSchema, {
    workspace: { poolName: "durable", capacityBytes: 20n << 30n },
    harnessStore: { poolName: "fast", capacityBytes: (1n << 53n) + 1n },
    name: "test-preset",
    backend: { case: "kubernetesPod", value: { resources: TEST_RESOURCES } },
    identity: { case: "newIdentity", value: { policySets: ["test-basic"] } },
    sessionPreset: "test-session-preset",
  });
  const groupPreset = create(EnvironmentPresetSchema, {
    ...preset,
    name: "test-group-preset",
    identity: { case: "existingIdentity", value: "test-group" },
  });
  vi.spyOn(appConfigClient, "listEnvironmentPresets").mockResolvedValue(
    create(ListEnvironmentPresetsResponseSchema, {
      presets: [preset, groupPreset],
      sessionPresets: {
        "test-session-preset": { harness: Harness.CODEX, model: "test-codex-b", cwd: "/state/workspaces/test" },
      },
    })
  );
  vi.spyOn(environmentClient, "listStoragePools").mockResolvedValue(pools);
  vi.spyOn(environmentClient, "createVolume").mockImplementation(async ({ uid }) => create(VolumeSchema, { uid }));
  vi.spyOn(appConfigClient, "getEnvironmentForm").mockResolvedValue({
    ...create(GetEnvironmentFormResponseSchema, { policySets: ["test-basic", "test-packages"] }),
    newEnvironmentDefaults,
  });
  const container = await renderWithMantine(
    <QueryClientProvider client={createAppQueryClient()}>
      <MemoryRouter>
        <EnvironmentsLiveProvider>
          <EnvironmentList onOpen={onOpen} />
        </EnvironmentsLiveProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
  await choose(container, "Launch preset", initialPreset);
  return { container, onOpen, volumes: volumes.served, identities: identities.served, inventory: inventory.served };
}

/** The toggle of a collapsible launch section, named by its title. */
function section(container: HTMLElement, title: "Pod resources" | "Volumes"): HTMLButtonElement {
  const toggle = [...container.querySelectorAll<HTMLButtonElement>("button[aria-expanded]")].find((node) =>
    node.textContent?.startsWith(title)
  );
  if (!toggle) throw new Error(`Missing ${title} section`);
  return toggle;
}

/** The launch form with both collapsible sections open, as an operator who edits them sees it. */
async function render(...args: Parameters<typeof renderCollapsed>) {
  const rendered = await renderCollapsed(...args);
  for (const title of ["Pod resources", "Volumes"] as const)
    await act(async () => section(rendered.container, title).click());
  return rendered;
}

function input(container: HTMLElement, label: string): HTMLInputElement {
  const element = [...container.querySelectorAll("label")].find((node) => node.textContent === label);
  const control = element?.control;
  if (!(control instanceof HTMLInputElement)) throw new Error(`Missing ${label} input`);
  return control;
}

async function choose(container: HTMLElement, label: string, value: string): Promise<void> {
  await act(async () => input(container, label).click());
  const option = options(container, label).find((node) => node.textContent === value);
  if (!option) throw new Error(`Missing ${value} option`);
  await act(async () => option.click());
}

/** Type into a controlled input the way a keyboard does, so React sees the change. */
async function type(element: HTMLInputElement, value: string): Promise<void> {
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set;
  if (!setter) throw new Error("HTMLInputElement.value has no setter");
  await act(async () => {
    setter.call(element, value);
    element.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

function options(container: HTMLElement, label: string): HTMLElement[] {
  const listId = input(container, label).getAttribute("aria-controls");
  const list = listId ? document.getElementById(listId) : null;
  if (!list) throw new Error(`Missing ${label} options`);
  return [...list.querySelectorAll<HTMLElement>('[role="option"]')];
}

it("keeps session defaults in the app config instead of writing them onto an Environment", async () => {
  const { container } = await render();
  expect(input(container, "Memory limit").value).toBe("8Gi");
  expect(container.textContent).toContain("Session defaults stay in app configuration");
  expect(container.textContent).not.toContain("Session launch defaults");
});

it("pre-fills the preset's policy sets, hides picked sets, and sends the picks", async () => {
  const { container, onOpen } = await render();
  expect(container.textContent).toContain("test-basic");
  await act(async () => input(container, "Policy sets").click());
  expect(options(container, "Policy sets").map((node) => node.textContent)).toEqual(["test-packages"]);
  await act(async () => input(container, "Policy sets").click());
  await choose(container, "Policy sets", "test-packages");
  const post = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  await type(input(container, "Name"), "picked");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment");
  if (!button) throw new Error("Missing New environment button");
  await act(async () => button.click());
  expect(post).toHaveBeenCalledWith(
    expect.objectContaining({
      name: "picked",
      spec: expect.objectContaining({
        backend: {
          case: "kubernetesPod",
          value: expect.objectContaining({
            resources: expect.objectContaining({
              requests: expect.objectContaining(TEST_RESOURCES.requests),
              limits: expect.objectContaining(TEST_RESOURCES.limits),
            }),
          }),
        },
      }),
      preset: "test-preset",
      wakeOnSend: false,
    }),
    "picked",
    ["test-basic", "test-packages"],
    expect.any(Function)
  );
  expect(onOpen).toHaveBeenCalledExactlyOnceWith(CREATED.name);
});

it("allows an operator to remove the preset's policy set and sends an explicit empty list", async () => {
  const { container } = await render();
  await act(async () => {
    const pill = [...container.querySelectorAll<HTMLElement>(".mantine-Pill-root")].find((node) =>
      node.textContent?.includes("test-basic")
    );
    const remove = pill?.querySelector<HTMLButtonElement>(".mantine-Pill-remove");
    if (!remove) throw new Error("Missing selected test-basic policy set control");
    remove.click();
  });
  const post = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  await type(input(container, "Name"), "without-sets");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment");
  if (!button) throw new Error("Missing New environment button");
  await act(async () => button.click());
  expect(post).toHaveBeenCalledWith(expect.anything(), expect.any(String), [], expect.any(Function));
});

it("starts Pod resources and Volumes collapsed, summarizing their values or what a launch still needs", async () => {
  const { container } = await renderCollapsed();
  const resources = section(container, "Pod resources");
  const volumes = section(container, "Volumes");
  expect(resources.getAttribute("aria-expanded")).toBe("false");
  expect(volumes.getAttribute("aria-expanded")).toBe("false");
  expect(container.querySelector('[role="group"][aria-label="Workspace volume"]')).toBeNull();
  expect(resources.textContent).toContain("Limits 2 CPU, 8Gi memory");
  await vi.waitFor(() => expect(volumes.textContent).toContain("New 20.0 GiB workspace volume on durable"));
  // The preset's values launch without either section opened.
  await vi.waitFor(() => expect(launchButton(container).disabled).toBe(false));

  await act(async () => volumes.click());
  await act(async () => volumeSource(container, "Workspace volume", "existing").click());
  await act(async () => volumes.click());
  expect(volumes.textContent).toContain("Workspace: Choose a volume to reuse");
  expect(launchButton(container).disabled).toBe(true);
});

it("needs CPU and memory, and sends the sizes an operator edits", async () => {
  const { container } = await render();
  await type(input(container, "Name"), "picked");
  await type(input(container, "Memory limit"), "");
  expect(launchButton(container).disabled).toBe(true);
  expect(section(container, "Pod resources").textContent).toContain("Fill in Memory limit");
  await type(input(container, "Memory limit"), "4Gi");
  await type(input(container, "Ephemeral storage request"), "");
  const post = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  await act(async () => launchButton(container).click());
  expect(post.mock.calls[0]![0].spec?.backend).toMatchObject({
    case: "kubernetesPod",
    value: { resources: { requests: { memory: "1Gi", ephemeralStorage: "" }, limits: { cpu: "2", memory: "4Gi" } } },
  });
});

it("launches a VM with a block workspace, whose picker offers only block volumes", async () => {
  const workspace = (uid: string, layout: VolumeLayout) =>
    create(VolumeSchema, {
      uid,
      layout,
      identityUid: GROUP_IDENTITY,
      purpose: VolumePurpose.WORKSPACE,
      backing: backing(uid),
    });
  const { container } = await render(
    UNSET_DEFAULTS,
    [GROUP_IDENTITY],
    [workspace("tree", VolumeLayout.DIRECTORY_TREE), workspace("disk", VolumeLayout.BLOCK_FILESYSTEM)]
  );
  await choose(container, "Launch preset", "test-group-preset");
  await act(async () => volumeSource(container, "Workspace volume", "existing").click());
  await act(async () => volumeButton(container, "Select tree").click());
  expect(launchButton(container).disabled).toBe(false);
  await act(async () => container.querySelector<HTMLInputElement>('input[type="radio"][value="vm"]')!.click());
  // A Pod's workspace does not fit a VM.
  expect(launchButton(container).disabled).toBe(true);
  await act(async () => volumeButton(container, "Change Workspace volume").click());
  expect(container.querySelector('button[aria-label="Select tree"]')).toBeNull();
  expect(container.querySelector('button[aria-label="Select disk"]')).not.toBeNull();
  await act(async () => volumeSource(container, "Workspace volume", "new").click());

  const post = vi.spyOn(environmentClient, "createEnvironment").mockResolvedValue(CREATED);
  await act(async () => launchButton(container).click());
  expect(vi.mocked(environmentClient.createVolume).mock.calls.map(([request]) => request.layout)).toEqual([
    VolumeLayout.BLOCK_FILESYSTEM,
    VolumeLayout.DIRECTORY_TREE,
  ]);
  expect(post.mock.calls[0]![0].spec?.backend.case).toBe("kubernetesVm");
});

it("keeps the creation form and reports rejection without navigating", async () => {
  const { container, onOpen } = await render();
  vi.spyOn(environmentClient, "launchEnvironment").mockRejectedValue(new Error("Test creation refused"));
  await type(input(container, "Name"), "test-not-created");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment");
  if (!button) throw new Error("Missing New environment button");
  await act(async () => button.click());
  // react-query reports the failure from a timer, which can land after the click's act.
  await vi.waitFor(() => expect(container.textContent).toContain("Test creation refused"));
  expect(onOpen).not.toHaveBeenCalled();
  await act(async () => launchButton(container, "Edit launch").click());
  await vi.waitFor(() => expect(input(container, "Name").value).toBe("test-not-created"));
});

it("holds New environment while it is created, so a second click creates nothing more", async () => {
  const { container, onOpen } = await render();
  const launch = vi
    .spyOn(environmentClient, "launchEnvironment")
    .mockImplementation(() => new Promise<never>(() => {}));
  await type(input(container, "Name"), "test-being-created");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment");
  if (!button) throw new Error("Missing New environment button");
  await act(async () => button.click());
  await vi.waitFor(() => expect(button.dataset.loading).toBe("true"));
  await act(async () => button.click());

  expect(launch).toHaveBeenCalledOnce();
  expect(onOpen).not.toHaveBeenCalled();
});

it("lets a suspended environment be deleted", () => {
  const suspended = Object.assign(clone(EnvironmentDescriptorSchema, CREATED_INVENTORY), {
    observedState: { operatingMode: OperatingMode.SUSPENDED, phase: EnvironmentPhase.SUSPENDED },
  });
  expect(environmentSummary(suspended)).toEqual({ label: "Suspended", kind: "suspended" });
  expect(deletable(suspended)).toBe(true);
});

it("keeps lifecycle actions unavailable until the controller reports a mode", async () => {
  const unknown = Object.assign(clone(EnvironmentDescriptorSchema, CREATED_INVENTORY), {
    observedState: { operatingMode: OperatingMode.UNSPECIFIED, phase: EnvironmentPhase.UNSPECIFIED },
  });
  const container = await renderWithMantine(
    <QueryClientProvider client={createAppQueryClient()}>
      <SuspendResume environment={unknown} />
    </QueryClientProvider>
  );

  expect(container.querySelector<HTMLButtonElement>('[aria-label="Environment mode unavailable"]')?.disabled).toBe(
    true
  );
  expect(deletable(unknown)).toBe(false);
});

it("creates under the preset-derived placeholder when the name is left empty", async () => {
  const { container } = await render();
  expect(input(container, "Name").placeholder).toBe("test-preset-1");
  const post = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment");
  if (!button) throw new Error("Missing New environment button");
  await act(async () => button.click());
  expect(post).toHaveBeenCalledWith(
    expect.objectContaining({ name: "test-preset-1" }),
    expect.any(String),
    expect.anything(),
    expect.any(Function)
  );
});

it("skips retained identities and occupied Environment names when launching with preset grants", async () => {
  liveEnvironmentData.opening = { environments: [testEnvironment("test-preset-2", CREATED.uid)] };
  const { container } = await render(UNSET_DEFAULTS, ["test-preset-1"]);
  expect(input(container, "Name").placeholder).toBe("test-preset-3");
  expect(input(container, "Identity name").value).toBe("test-preset-3");
  expect(input(container, "Policy sets")).toBeTruthy();
  const launch = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment")!;
  await act(async () => button.click());
  expect(launch).toHaveBeenCalledWith(
    expect.objectContaining({ name: "test-preset-3" }),
    "test-preset-3",
    ["test-basic"],
    expect.any(Function)
  );
});

it("allows explicitly choosing a retained identity with its current grants", async () => {
  const { container } = await render(UNSET_DEFAULTS, ["test-preset-1"]);
  await type(input(container, "Name"), "test-preset-1");
  expect(input(container, "Identity name").value).toBe("test-preset-1-1");
  expect(input(container, "Policy sets")).toBeTruthy();
  await type(input(container, "Identity name"), "test-preset-1");
  expect(container.textContent).toContain("Uses this existing identity and its current grants.");
  const sets = container.querySelector('[aria-label="Effective policy sets"]');
  expect([...(sets?.querySelectorAll("li") ?? [])].map((item) => item.textContent)).toEqual(["existing-reader"]);
  const create = vi.spyOn(environmentClient, "createEnvironment").mockResolvedValue(CREATED as never);
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment")!;
  await act(async () => button.click());
  expect(create).toHaveBeenCalledWith(
    expect.objectContaining({
      name: "test-preset-1",
      actingIdentityUid: "test-preset-1",
    })
  );
});

it("launches a preset that names an Identity into that Identity, binding no policy sets", async () => {
  const { container } = await renderCollapsed(UNSET_DEFAULTS, ["test-group"], [], testPools(), "test-group-preset");
  expect(input(container, "Identity name").value).toBe("test-group");
  expect(container.textContent).toContain("Uses this existing identity and its current grants.");
  expect(() => input(container, "Policy sets")).toThrow();
  const launch = vi.spyOn(environmentClient, "launchEnvironment");
  const create = vi.spyOn(environmentClient, "createEnvironment").mockResolvedValue(CREATED as never);
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment")!;
  await act(async () => button.click());
  expect(create).toHaveBeenCalledWith(
    expect.objectContaining({ actingIdentityUid: "test-group", preset: "test-group-preset" })
  );
  expect(launch).not.toHaveBeenCalled();
});

it("refuses to launch a preset whose Identity does not exist instead of creating one", async () => {
  const { container } = await render(UNSET_DEFAULTS, []);
  await choose(container, "Launch preset", "test-group-preset");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment")!;
  expect(button.disabled).toBe(true);
  expect(container.textContent).toContain("The preset's Identity test-group does not exist.");
});

it("requires choosing an existing Identity again after its name is reused", async () => {
  const { container, identities } = await render(UNSET_DEFAULTS, ["retained"]);
  const identityInput = input(container, "Identity name");
  await type(identityInput, "retained");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment")!;
  expect(button.disabled).toBe(false);
  await act(async () =>
    identities
      .at(-1)!
      .send({ frame: { case: "upsert", value: { identity: { name: "retained", uid: "replacement-uid" } } } })
  );
  expect(button.disabled).toBe(true);
  expect(container.textContent).toContain("Choose the current Identity again.");

  const create = vi.spyOn(environmentClient, "createEnvironment").mockResolvedValue(CREATED as never);
  await choose(container, "Identity name", "retained");
  expect(button.disabled).toBe(false);
  await act(async () => button.click());
  expect(create).toHaveBeenCalledWith(expect.objectContaining({ actingIdentityUid: "replacement-uid" }));
});

it("waits for the Environment inventory before launching with a suggested name", async () => {
  liveEnvironmentData.opening = null;
  const { container } = await render();
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment")!;
  expect(button.disabled).toBe(true);
});

it("lets an operator opt a new Environment into wake on message", async () => {
  const { container } = await render();
  const wakeCheckbox = container.querySelector<HTMLInputElement>('input[type="checkbox"]');
  if (!wakeCheckbox) throw new Error("Missing Wake on message checkbox");
  expect(wakeCheckbox.checked).toBe(false);
  await act(async () => wakeCheckbox.click());
  expect(wakeCheckbox.checked).toBe(true);

  const post = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  await type(input(container, "Name"), "wake-enabled");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment");
  if (!button) throw new Error("Missing New environment button");
  await act(async () => button.click());

  expect(post).toHaveBeenCalledWith(
    expect.objectContaining({ wakeOnSend: true }),
    expect.any(String),
    expect.anything(),
    expect.any(Function)
  );
});

it("starts a new Environment with the app's wake and idle suspension defaults whatever the preset", async () => {
  const { container } = await render(
    create(NewEnvironmentDefaultsSchema, {
      wakeOnSend: true,
      idleSuspendAfter: create(DurationSchema, { seconds: 900n }),
    })
  );
  const wakeCheckbox = container.querySelector<HTMLInputElement>('input[type="checkbox"]');
  if (!wakeCheckbox) throw new Error("Missing Wake on message checkbox");
  expect(wakeCheckbox.checked).toBe(true);
  expect(input(container, "Suspend when idle (min)").value).toBe("15");

  const post = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  await type(input(container, "Name"), "defaulted");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment");
  if (!button) throw new Error("Missing New environment button");
  await act(async () => button.click());

  expect(post).toHaveBeenCalledWith(
    expect.objectContaining({ wakeOnSend: true, idleSuspendAfter: expect.objectContaining({ seconds: 900n }) }),
    expect.any(String),
    expect.anything(),
    expect.any(Function)
  );
});

it("shows existing wake policy and updates the displayed Environment incarnation", async () => {
  const environment = clone(EnvironmentDescriptorSchema, CREATED_INVENTORY);
  environment.configuration!.wakeOnSend = true;
  liveEnvironmentData.opening = { environments: [environment] };
  const { container } = await render();
  const checkbox = container.querySelector<HTMLInputElement>(
    'input[aria-label="Wake on message for test-created-environment"]'
  );
  if (!checkbox) throw new Error("Missing existing Environment Wake on message checkbox");
  expect(checkbox.checked).toBe(true);

  const patch = vi.spyOn(environmentClient, "setEnvironmentWakeOnSend").mockResolvedValue(undefined);
  await act(async () => checkbox.click());

  expect(patch).toHaveBeenCalledWith(
    expect.objectContaining({ name: CREATED_INVENTORY.name, uid: CREATED_INVENTORY.uid }),
    false
  );
  expect(checkbox.checked).toBe(false);
});

it("clears the pending wake policy when the request fails at the transport", async () => {
  const environment = clone(EnvironmentDescriptorSchema, CREATED_INVENTORY);
  environment.configuration!.wakeOnSend = false;
  liveEnvironmentData.opening = { environments: [environment] };
  const { container } = await render();
  const checkbox = container.querySelector<HTMLInputElement>(
    'input[aria-label="Wake on message for test-created-environment"]'
  );
  if (!checkbox) throw new Error("Missing existing Environment Wake on message checkbox");
  vi.spyOn(environmentClient, "setEnvironmentWakeOnSend").mockRejectedValue(new Error("Network disconnected"));

  await act(async () => checkbox.click());

  expect(checkbox.checked).toBe(false);
  expect(checkbox.disabled).toBe(false);
  expect(container.textContent).toContain("Network disconnected");
});

it("flags an invalid typed name and refuses to create", async () => {
  const { container } = await render();
  await type(input(container, "Name"), "Bad_Name");
  expect(input(container, "Name").getAttribute("aria-invalid")).toBe("true");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment");
  expect(button?.hasAttribute("disabled")).toBe(true);
});

it("sends the idle suspension time typed in minutes as seconds", async () => {
  const { container } = await render();
  await type(input(container, "Suspend when idle (min)"), "90");
  const post = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  await type(input(container, "Name"), "napper");
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New environment");
  if (!button) throw new Error("Missing New environment button");
  await act(async () => button.click());

  expect(post).toHaveBeenCalledWith(
    expect.objectContaining({ idleSuspendAfter: expect.objectContaining({ seconds: 5400n }) }),
    expect.any(String),
    expect.anything(),
    expect.any(Function)
  );
});

function idleInput(container: HTMLElement): HTMLInputElement {
  const control = container.querySelector<HTMLInputElement>(
    'input[aria-label="Idle suspend minutes for test-created-environment"]'
  );
  if (!control) throw new Error("Missing existing Environment idle suspend input");
  return control;
}

async function press(element: HTMLElement, key: string): Promise<void> {
  await act(async () => {
    element.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
  });
}

it("shows an Environment's idle suspension time and saves an edit to the incarnation shown", async () => {
  const environment = clone(EnvironmentDescriptorSchema, CREATED_INVENTORY);
  environment.configuration!.idleSuspendAfter = create(DurationSchema, { seconds: 1800n });
  liveEnvironmentData.opening = { environments: [environment] };
  const { container } = await render();
  expect(idleInput(container).value).toBe("30");

  const patch = vi.spyOn(environmentClient, "setEnvironmentIdleSuspend").mockResolvedValue(undefined);
  await type(idleInput(container), "45");
  await press(idleInput(container), "Enter");

  expect(patch).toHaveBeenCalledWith(
    expect.objectContaining({ name: CREATED_INVENTORY.name, uid: CREATED_INVENTORY.uid }),
    2700
  );
});

it("turns idle suspension off when the time is cleared", async () => {
  const environment = clone(EnvironmentDescriptorSchema, CREATED_INVENTORY);
  environment.configuration!.idleSuspendAfter = create(DurationSchema, { seconds: 1800n });
  liveEnvironmentData.opening = { environments: [environment] };
  const { container } = await render();
  const patch = vi.spyOn(environmentClient, "setEnvironmentIdleSuspend").mockResolvedValue(undefined);

  await type(idleInput(container), "");
  await press(idleInput(container), "Enter");

  expect(patch).toHaveBeenCalledWith(
    expect.objectContaining({ name: CREATED_INVENTORY.name, uid: CREATED_INVENTORY.uid }),
    null
  );
});

it("puts back the stored idle suspension time and reports a refused edit", async () => {
  const environment = clone(EnvironmentDescriptorSchema, CREATED_INVENTORY);
  environment.configuration!.idleSuspendAfter = create(DurationSchema, { seconds: 1800n });
  liveEnvironmentData.opening = { environments: [environment] };
  const { container } = await render();
  vi.spyOn(environmentClient, "setEnvironmentIdleSuspend").mockRejectedValue(new Error("Test edit refused"));

  await type(idleInput(container), "45");
  await press(idleInput(container), "Enter");

  await vi.waitFor(() => expect(container.textContent).toContain("Test edit refused"));
  expect(idleInput(container).value).toBe("30");
});

it("holds and reports only the Environment being suspended while another one is suspended too", async () => {
  liveEnvironmentData.opening = {
    environments: [
      readyEnvironment("test-environment-a", "test-uid-a"),
      readyEnvironment("test-environment-b", "test-uid-b"),
    ],
  };
  const { container } = await render();
  let refuse!: (reason: Error) => void;
  const suspend = vi
    .spyOn(environmentClient, "suspendEnvironment")
    .mockImplementation((target) =>
      target.uid === "test-uid-a" ? new Promise<void>((_, reject) => (refuse = reject)) : Promise.resolve()
    );
  const row = (name: string) => {
    const action = container.querySelector(`button[aria-label="More actions for ${name}"]`);
    const found = action?.closest("tr");
    if (!found) throw new Error(`Missing row for ${name}`);
    return found;
  };
  const suspendButton = (name: string) => {
    const button = row(name).querySelector<HTMLButtonElement>('button[aria-label="Suspend"]');
    if (!button) throw new Error(`Missing Suspend for ${name}`);
    return button;
  };

  await act(async () => suspendButton("test-environment-a").click());
  await vi.waitFor(() => expect(suspendButton("test-environment-a").dataset.loading).toBe("true"));
  expect(suspendButton("test-environment-b").disabled).toBe(false);
  await act(async () => suspendButton("test-environment-b").click());
  await act(async () => refuse(new Error("Test suspend refused")));

  await vi.waitFor(() =>
    expect(row("test-environment-a").nextElementSibling?.textContent).toContain("Test suspend refused")
  );
  expect([...container.querySelectorAll('[role="alert"]')].map((node) => node.textContent)).toEqual([
    "Test suspend refused",
  ]);
  expect(suspendButton("test-environment-a").dataset.loading).toBeUndefined();
  expect(suspend.mock.calls.map(([target]) => target.uid)).toEqual(["test-uid-a", "test-uid-b"]);
});

it("requires a sample of the pressured resource before declaring recovery", () => {
  const pressure = nextWarnings(
    [],
    create(EnvironmentResourceSummarySchema, { status: ResourceStatus.AVAILABLE, warnings: [{ resourceId: "disk" }] })
  );
  const offline = nextWarnings(pressure, undefined);
  expect(offline).toEqual([{ warning: pressure[0].warning, stale: true }]);
  const partial = nextWarnings(
    offline,
    create(EnvironmentResourceSummarySchema, { status: ResourceStatus.AVAILABLE, sampledResourceIds: ["memory"] })
  );
  expect(partial).toEqual(offline);
  expect(
    nextWarnings(
      partial,
      create(EnvironmentResourceSummarySchema, { status: ResourceStatus.AVAILABLE, sampledResourceIds: ["disk"] })
    )
  ).toEqual([]);
});

it("waits for the Environments, named for their watch", async () => {
  liveEnvironmentData.opening = null;
  const { container } = await render();
  expect(container.querySelector('[aria-label="Waiting for Environments"]')).not.toBeNull();
  expect(container.querySelector('button[aria-label="Suspend"]')).toBeNull();
});

it("retains Environment rows under Last seen but fences their controls until the replacement inventory completes", async () => {
  liveEnvironmentData.opening = null;
  const { container, inventory: watches } = await render();
  const inventory = () => watches.at(-1)!;
  const button = () => container.querySelector<HTMLButtonElement>('button[aria-label="Suspend"]');
  const upsert = (name: string, uid: string) => ({
    frame: { case: "upsert" as const, value: readyEnvironment(name, uid) },
  });
  await act(async () => {
    inventory().send(upsert("original", "u1"));
    inventory().send({ frame: { case: "caughtUp", value: {} } });
  });
  expect(button()?.disabled).toBe(false);
  vi.useFakeTimers();
  try {
    await act(async () => inventory().drop());
    expect(button()?.disabled).toBe(true);
    expect(container.textContent).not.toContain("Last seen");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(container.textContent).toContain("Last seen");
    await act(async () => inventory().send(upsert("replacement", "u2")));
    expect(container.textContent).toContain("original");
    expect(container.textContent).not.toContain("replacement");
    expect(container.textContent).toContain("Last seen");
    expect(button()?.disabled).toBe(true);
    await act(async () =>
      inventory().send({
        frame: { case: "removed", value: { uid: "u1" } },
      })
    );
    expect(container.textContent).toContain("original");
    expect(button()?.disabled).toBe(true);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    await act(async () => {
      inventory().send(upsert("replacement", "u2"));
      inventory().send({ frame: { case: "caughtUp", value: {} } });
    });
    expect(container.textContent).toContain("replacement");
    expect(container.textContent).not.toContain("original");
    expect(container.textContent).not.toContain("Last seen");
    expect(button()?.disabled).toBe(false);
  } finally {
    vi.useRealTimers();
  }
});

function volumeButton(container: HTMLElement, label: string): HTMLButtonElement {
  const button = container.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`);
  if (!button) throw new Error(label);
  return button;
}

function volumeSource(
  container: HTMLElement,
  slot: "Workspace volume" | "Harness store",
  source: "new" | "existing"
): HTMLInputElement {
  const option = container.querySelector<HTMLInputElement>(`[aria-label="${slot} source"] input[value="${source}"]`);
  if (!option) throw new Error(`${slot} ${source}`);
  return option;
}

function backing(claimUid: string, state: State = State.BOUND, storageClass = "test") {
  return {
    case: "kubernetes" as const,
    value: create(KubernetesVolumeBackingSchema, { claimUid, state, storageClass }),
  };
}

function environmentInventory() {
  return rpcWatchRoute(EnvironmentService.method.watchEnvironments, (watch) => {
    watch.send({ frame: { case: "upsert", value: { uid: "known", name: "ready-environment" } } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  }).route;
}

async function mountVolumes(listPools: typeof environmentClient.listStoragePools) {
  vi.spyOn(environmentClient, "listStoragePools").mockImplementation(listPools);
  return renderWithMantine(
    <QueryClientProvider client={createAppQueryClient()}>
      <MemoryRouter>
        <EnvironmentsLiveProvider>
          <ReferenceDirectoryProvider>
            <VolumesPage />
          </ReferenceDirectoryProvider>
        </EnvironmentsLiveProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

async function renderVolumes(volumes: Volume[], listPools: typeof environmentClient.listStoragePools = async () => []) {
  const inventory = rpcWatchRoute(EnvironmentService.method.watchVolumes, (watch) => {
    if (inventory.served.length > 1) return;
    for (const value of volumes) watch.send({ frame: { case: "upsert", value } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  vi.stubGlobal("fetch", rpcFetch([inventory.route, environmentInventory()]));
  const container = await mountVolumes(listPools);
  return { container, watch: inventory.served[0]!, watches: inventory.served };
}

it("resolves pools by current UID and distinguishes zero, unlimited and unknown", async () => {
  const { container } = await renderVolumes(
    [
      create(VolumeSchema, { uid: "assigned", poolUid: "current" }),
      create(VolumeSchema, { uid: "old", poolUid: "retired" }),
    ],
    async () => [
      create(StoragePoolSchema, {
        uid: "current",
        name: "blocked",
        spec: { ceilingBytes: 0n },
        requestedBytes: 9007199254740993n,
      }),
      create(StoragePoolSchema, { uid: "original", name: "unlimited", spec: {} }),
    ]
  );
  const rows = () =>
    [...container.querySelectorAll('table[aria-label="Retained volumes"] tbody tr')].map((row) => row.textContent);
  await vi.waitFor(() => expect(rows().find((row) => row?.includes("assigned"))).toContain("blocked"));
  expect(rows().find((row) => row?.includes("old"))).toContain("Unknown pool · retired");
  const pools = container.querySelector('table[aria-label="Storage pools"]')!;
  for (const toggle of pools.querySelectorAll<HTMLButtonElement>("button[aria-expanded]"))
    await act(async () => toggle.click());
  expect(pools.textContent).toContain("Requested9007199254740993 bytes");
  expect(pools.textContent).toContain("Ceiling0 bytes");
  expect(pools.querySelector('[aria-label="Unlimited"]')).not.toBeNull();
});

it("keeps deletion available during pool reads and drops stale totals on refresh failure", async () => {
  const volume = create(VolumeSchema, {
    uid: "disk",
    purpose: VolumePurpose.WORKSPACE,
    poolUid: "pool-1",
    backing: backing("claim"),
  });
  let fail = false;
  const { container } = await renderVolumes([volume], async () => {
    if (fail) throw new Error("Pool read failed");
    return [create(StoragePoolSchema, { uid: "pool-1", name: "builds", requestedBytes: 10n << 30n })];
  });
  await vi.waitFor(() => expect(container.textContent).toContain("10.0 GiB"));
  fail = true;
  await act(async () => launchButton(container, "Refresh pools").click());
  await vi.waitFor(() => expect(container.textContent).toContain("Pool read failed"));
  expect(container.textContent).not.toContain("10.0 GiB");
  expect(container.textContent).toContain("Pool UID · pool-1");
  expect(volumeButton(container, "Delete volume disk").disabled).toBe(false);
});

it("invalidates an open confirmation when another client attaches a volume", async () => {
  const volume = create(VolumeSchema, {
    uid: "workspace",
    purpose: VolumePurpose.WORKSPACE,
    backing: backing("claim"),
  });
  const { container, watch } = await renderVolumes([volume]);
  await act(async () => volumeButton(container, "Delete volume workspace").click());
  const confirm = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
    (b) => b.textContent === "Delete volume"
  )!;
  expect(confirm.disabled).toBe(false);
  await act(async () => watch.send({ frame: { case: "upsert", value: { ...volume, environmentUid: "other" } } }));
  expect(confirm.disabled).toBe(true);
  expect(container.textContent).toContain("other");
  expect(container.querySelector('a[href="/environments/ready-environment"]')).toBeNull();
  await act(async () => watch.send({ frame: { case: "upsert", value: { ...volume, environmentUid: "known" } } }));
  expect(container.querySelector('a[href="/environments/ready-environment"]')?.textContent).toBe("ready-environment");
});

it("waits for the volumes, named for their watch", async () => {
  vi.stubGlobal(
    "fetch",
    rpcFetch([rpcWatchRoute(EnvironmentService.method.watchVolumes).route, environmentInventory()])
  );
  const container = await mountVolumes(async () => []);
  const table = container.querySelector('table[aria-label="Retained volumes"]')!;
  expect(table.querySelector('[role="status"]')?.getAttribute("aria-label")).toBe("Waiting for Volumes");
  // The table's header stays; no rows claim it is empty.
  expect(table.querySelector("thead")).not.toBeNull();
  expect(table.querySelectorAll('tbody:not([role="status"])')).toHaveLength(0);
});

it("makes inventory read-only when a volume arrives without a UID", async () => {
  const volume = create(VolumeSchema, { uid: "disk", backing: backing("claim") });
  const { container, watch } = await renderVolumes([volume]);
  expect(volumeButton(container, "Delete volume disk").disabled).toBe(false);
  await act(async () => watch.send({ frame: { case: "upsert", value: { backing: backing("other") } } }));
  expect(volumeButton(container, "Delete volume disk").disabled).toBe(true);
  expect(container.querySelectorAll('table[aria-label="Retained volumes"] tbody tr')).toHaveLength(1);
});

it("keeps the last rows read-only, marked Last seen, until the full replacement arrives", async () => {
  vi.useFakeTimers();
  try {
    const volume = create(VolumeSchema, { uid: "disk", backing: backing("claim") });
    const { container, watch, watches } = await renderVolumes([volume]);
    await act(async () => watch.drop());
    expect(volumeButton(container, "Delete volume disk").disabled).toBe(true);
    expect(container.textContent).not.toContain("Last seen");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(container.textContent).toContain("Last seen");
    const replacement = create(VolumeSchema, { uid: "new", backing: backing("other") });
    await act(async () => watches[1]!.send({ frame: { case: "upsert", value: replacement } }));
    // The replacement stream is open, but its opening has not caught up: the rows shown are still the old ones.
    expect(container.textContent).toContain("Last seen");
    expect(volumeButton(container, "Delete volume disk").disabled).toBe(true);
    expect(container.textContent).not.toContain("new");
    await act(async () => watches[1]!.send({ frame: { case: "caughtUp", value: {} } }));
    expect(container.textContent).not.toContain("Last seen");
    expect(container.textContent).not.toContain("disk");
    expect(volumeButton(container, "Delete volume new").disabled).toBe(false);
  } finally {
    vi.useRealTimers();
  }
});

it("links a detached Session and says why its retained store cannot be deleted", async () => {
  vi.spyOn(sessionsLive, "useSessionInventory").mockReturnValue({
    sessions: [create(SessionSchema, { sessionId: "detached", status: { detached: true, harnessStoreUid: "store" } })],
    metadata: new Map(),
    stream: liveStream("Sessions"),
  });
  const { container } = await renderVolumes([
    create(VolumeSchema, {
      uid: "store",
      purpose: VolumePurpose.HARNESS_STORE,
      backing: backing("owned"),
    }),
  ]);
  expect(container.querySelector('a[href="/sessions/detached"]')).not.toBeNull();
  const remove = volumeButton(container, "Delete volume store");
  expect(remove.disabled).toBe(true);
  // A tap lands on the explanation around the disabled button.
  await act(async () => remove.parentElement!.click());
  expect(document.querySelector('[role="tooltip"]')?.textContent).toContain("An open Session uses this harness store");
});

it("frees a harness store once every Session keeping it is closed, or once its claim is missing", async () => {
  const { OPEN, CLOSED } = SessionStatus_Admission;
  const keeps: [string, string, SessionStatus_Admission][] = [
    ["closed", "closed-store", CLOSED],
    ["open", "open-store", OPEN],
    ["open-on-missing", "missing-store", OPEN],
  ];
  vi.spyOn(sessionsLive, "useSessionInventory").mockReturnValue({
    sessions: keeps.map(([sessionId, harnessStoreUid, admission]) =>
      create(SessionSchema, { sessionId, status: { detached: true, harnessStoreUid, admission } })
    ),
    metadata: new Map(),
    stream: liveStream("Sessions"),
  });
  const store = (uid: string, state = State.BOUND) =>
    create(VolumeSchema, { uid, purpose: VolumePurpose.HARNESS_STORE, backing: backing(uid, state) });
  const { container } = await renderVolumes([
    store("closed-store"),
    store("open-store"),
    store("missing-store", State.MISSING),
  ]);
  expect(volumeButton(container, "Delete volume closed-store").disabled).toBe(false);
  expect(volumeButton(container, "Delete volume missing-store").disabled).toBe(false);
  expect(volumeButton(container, "Delete volume open-store").disabled).toBe(true);
  // Delete unused offers both, but takes a closed Session's store only when asked to.
  const remove = vi.spyOn(environmentClient, "deleteVolume").mockResolvedValue(undefined);
  await act(async () =>
    [...container.querySelectorAll("button")].find((b) => b.textContent === "Delete unused (2)")!.click()
  );
  const group = (name: string) => {
    const label = [...document.querySelectorAll<HTMLLabelElement>('[role="dialog"] label')].find(
      (l) => l.textContent === name
    )!;
    return document.getElementById(label.htmlFor) as HTMLInputElement;
  };
  const confirm = (name: string) =>
    [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find((b) => b.textContent === name)!;
  expect(group("Kubernetes claim missing").checked).toBe(true);
  expect(group("Harness stores of closed Sessions").checked).toBe(false);
  expect(confirm("Delete 1 volume")).toBeDefined();
  await act(async () => group("Harness stores of closed Sessions").click());
  await act(async () => confirm("Delete 2 volumes").click());
  expect(remove.mock.calls).toEqual([["missing-store"], ["closed-store"]]);
});

it("offers deletion only for unattached volumes with confirmed claim ownership", async () => {
  const rows = [
    State.PENDING,
    State.BOUND,
    State.LOST,
    State.MISSING,
    State.UNKNOWN,
    State.REPLACED,
    State.PROVISIONING,
    State.TERMINATING,
    State.UNSPECIFIED,
  ].map((state) => create(VolumeSchema, { uid: State[state], backing: backing("pinned", state) }));
  const { container } = await renderVolumes([
    ...rows,
    create(VolumeSchema, { uid: "no-backing", purpose: VolumePurpose.WORKSPACE }),
    create(VolumeSchema, {
      uid: "attached",
      backing: backing("pinned"),
      environmentUid: "environment",
    }),
    create(VolumeSchema, { uid: "no-pin", backing: backing("") }),
  ]);
  const enabled = container.querySelectorAll('tbody button[aria-label^="Delete volume"]:not(:disabled)');
  expect([...enabled].map((button) => button.getAttribute("aria-label"))).toEqual(
    ["PENDING", "BOUND", "LOST", "MISSING"].map((uid) => "Delete volume " + uid)
  );
});

it("only submits confirmed unused volumes and continues after a per-volume refusal", async () => {
  vi.spyOn(sessionsLive, "useSessionInventory").mockReturnValue({
    sessions: [create(SessionSchema, { sessionId: "detached", status: { detached: true, harnessStoreUid: "keep" } })],
    metadata: new Map(),
    stream: liveStream("Sessions"),
  });
  const workspace = create(VolumeSchema, {
    uid: "workspace",
    purpose: VolumePurpose.WORKSPACE,
    backing: backing("pinned"),
  });
  const store = (uid: string) =>
    create(VolumeSchema, {
      uid,
      purpose: VolumePurpose.HARNESS_STORE,
      backing: backing(uid),
    });
  const protectedRows = [
    store("keep"),
    { ...workspace, uid: "attached", environmentUid: "environment" },
    { ...store("uncertain"), backing: backing("uncertain", State.REPLACED) },
    { ...store("retry"), deleting: true, backing: backing("retry", State.TERMINATING) },
  ];
  const { container } = await renderVolumes([workspace, ...protectedRows, store("unused")]);
  const remove = vi
    .spyOn(environmentClient, "deleteVolume")
    .mockRejectedValueOnce(new Error("Now attached"))
    .mockResolvedValue(undefined);
  const bulk = [...container.querySelectorAll("button")].find((b) => b.textContent === "Delete unused (2)")!;
  await act(async () => bulk.click());
  expect(remove).not.toHaveBeenCalled();
  const confirm = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
    (b) => b.textContent === "Delete 2 volumes"
  )!;
  await act(async () => confirm.click());
  expect(remove.mock.calls).toEqual([["workspace"], ["unused"]]);
  expect(container.querySelector('[role="alert"]')?.textContent).toContain("workspace. Now attached");
});

it("observes claim changes after an unconfirmed delete and lets the operator finish it explicitly", async () => {
  const volume = create(VolumeSchema, {
    uid: "volume-a",
    purpose: VolumePurpose.WORKSPACE,
    backing: backing("pinned"),
  });
  const { container, watch } = await renderVolumes([volume]);
  const remove = vi
    .spyOn(environmentClient, "deleteVolume")
    .mockRejectedValueOnce(new Error("PVC still terminating"))
    .mockResolvedValue(undefined);
  const confirm = () =>
    [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
      (button) => button.textContent === "Delete volume"
    )!;
  const search = container.querySelector('input[type="search"]');
  await act(async () => volumeButton(container, "Delete volume volume-a").click());
  expect(remove).not.toHaveBeenCalled();
  await act(async () => confirm().click());
  expect(remove).toHaveBeenCalledExactlyOnceWith("volume-a");
  expect(container.querySelector('input[type="search"]')).toBe(search);
  expect(container.querySelector('[role="alert"]')?.textContent).toContain("PVC still terminating");
  await act(async () =>
    watch.send({
      frame: { case: "upsert", value: { ...volume, backing: backing("pinned", State.TERMINATING), deleting: true } },
    })
  );
  await act(async () => volumeButton(container, "Retry deleting volume volume-a").click());
  await act(async () => confirm().click());
  expect(remove).toHaveBeenCalledTimes(2);
  await act(async () => watch.send({ frame: { case: "removed", value: { uid: volume.uid } } }));
  expect(container.textContent).toContain("No retained volumes.");
  expect(container.querySelector('[role="alert"]')).toBeNull();
});

it("blocks an unavailable selection but lets the operator create a new volume while offline", async () => {
  const { container, volumes } = await render(UNSET_DEFAULTS, [GROUP_IDENTITY]);
  await choose(container, "Launch preset", "test-group-preset");
  const disk = create(VolumeSchema, {
    uid: "external",
    identityUid: GROUP_IDENTITY,
    purpose: VolumePurpose.WORKSPACE,
    layout: VolumeLayout.DIRECTORY_TREE,
    backing: backing("owned"),
  });
  await act(async () => volumeSource(container, "Workspace volume", "existing").click());
  await act(async () => volumes[0]!.send({ frame: { case: "upsert", value: disk } }));
  await act(async () => volumeButton(container, "Select external").click());
  await type(input(container, "Name"), "picked");
  const launch = [...container.querySelectorAll("button")].find((b) => b.textContent === "New environment")!;
  expect(launch.disabled).toBe(false);
  await act(async () => volumes[0]!.send({ frame: { case: "upsert", value: { ...disk, environmentUid: "another" } } }));
  expect(launch.disabled).toBe(true);
  expect(container.textContent).toContain("selected workspace volume is unavailable");
  await act(async () => volumes[0]!.send({ frame: { case: "upsert", value: disk } }));
  expect(launch.disabled).toBe(false);
  await act(async () => volumes[0]!.drop());
  expect(launch.disabled).toBe(true);
  expect(volumeSource(container, "Harness store", "existing").disabled).toBe(true);
  await act(async () => volumeSource(container, "Workspace volume", "new").click());
  expect(launch.disabled).toBe(false);
});

it("passes only available retained slots to the launch request", async () => {
  const { container } = await render(
    UNSET_DEFAULTS,
    [GROUP_IDENTITY],
    [
      create(VolumeSchema, {
        uid: "tree",
        identityUid: GROUP_IDENTITY,
        purpose: VolumePurpose.WORKSPACE,
        layout: VolumeLayout.DIRECTORY_TREE,
        capacityBytes: 10737418240n,
        backing: backing("a", State.BOUND, "hdd"),
      }),
      create(VolumeSchema, {
        uid: "store",
        identityUid: GROUP_IDENTITY,
        purpose: VolumePurpose.HARNESS_STORE,
        layout: VolumeLayout.DIRECTORY_TREE,
        capacityBytes: 10737418240n,
        backing: backing("b", State.PENDING, "ssd"),
      }),
      create(VolumeSchema, {
        uid: "busy",
        identityUid: GROUP_IDENTITY,
        purpose: VolumePurpose.HARNESS_STORE,
        layout: VolumeLayout.DIRECTORY_TREE,
        backing: backing("c"),
        environmentUid: "other",
      }),
    ]
  );
  await choose(container, "Launch preset", "test-group-preset");
  const post = vi.spyOn(environmentClient, "createEnvironment").mockResolvedValue(CREATED);
  const click = async (label: string) => {
    const button = [...container.querySelectorAll("button")].find((node) => node.textContent === label);
    if (!button) throw new Error(label);
    await act(async () => button.click());
  };

  await act(async () => volumeSource(container, "Workspace volume", "existing").click());
  await act(async () => volumeButton(container, "Select tree").click());
  await act(async () => volumeSource(container, "Harness store", "existing").click());
  expect(container.querySelector('button[aria-label="Select busy"]')).toBeNull();
  await act(async () => volumeButton(container, "Select store").click());
  await type(input(container, "Name"), "picked");
  await click("New environment");
  expect(post.mock.calls[0]?.[0]).toMatchObject(specMatching("tree", "store"));
});

function launchButton(container: HTMLElement, name = "New environment") {
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === name);
  if (!button) throw new Error("Missing " + name);
  return button;
}

async function pooledForm(initial: Volume[] = [], identityNames: string[] = []) {
  const pools = testPools();
  const form = await render(undefined, identityNames, initial, pools);
  await vi.waitFor(() => expect(launchButton(form.container).disabled).toBe(false));
  return { ...form, pools };
}

it("replays a lost volume reply then retries the same launch as the Identity it created, allocating nothing twice", async () => {
  const { container, onOpen, pools } = await pooledForm([], [LAUNCHED_IDENTITY]);
  expect(input(container, "Capacity (GiB)").value).toBe("20");
  expect(input(container, "Capacity (bytes)").value).toBe("9007199254740993");
  const allocated = new Set<string>();
  let lost = true;
  const allocate = vi
    .spyOn(environmentClient, "createVolume")
    .mockImplementation(async ({ uid, purpose, layout, capacityBytes, poolUid }) => {
      allocated.add(uid);
      if (purpose === VolumePurpose.HARNESS_STORE && lost) {
        lost = false;
        throw new Error("Reply lost");
      }
      return create(VolumeSchema, {
        uid,
        purpose,
        layout,
        capacityBytes,
        poolUid,
        backing: { case: "kubernetes", value: { storageClass: "resolved-storage" } },
      });
    });
  const launch = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  const createEnvironment = vi
    .spyOn(environmentClient, "createEnvironment")
    .mockRejectedValueOnce(new Error("Launch failed"))
    .mockResolvedValue(CREATED);
  await act(async () => launchButton(container).click());
  await vi.waitFor(() => expect(container.textContent).toContain("Reply lost"));
  expect(createEnvironment).not.toHaveBeenCalled();
  const workspace = allocate.mock.calls[0]![0];
  const store = allocate.mock.calls[1]![0];
  expect(workspace).toMatchObject({
    identityUid: LAUNCHED_IDENTITY,
    purpose: VolumePurpose.WORKSPACE,
    poolUid: "pool-a",
    layout: VolumeLayout.DIRECTORY_TREE,
    capacityBytes: 20n << 30n,
  });
  expect(store).toMatchObject({
    identityUid: LAUNCHED_IDENTITY,
    purpose: VolumePurpose.HARNESS_STORE,
    poolUid: "pool-b",
    layout: VolumeLayout.DIRECTORY_TREE,
    capacityBytes: 9007199254740993n,
  });
  expect(container.textContent).toContain(workspace.uid);
  expect(container.textContent).toContain("Created · resolved-storage");
  expect(container.textContent).toContain(store.uid);
  expect(container.textContent).toContain("Unconfirmed");
  pools[1]!.uid = "replacement";
  await act(async () => launchButton(container, "Retry launch").click());
  await vi.waitFor(() => expect(container.textContent).toContain("Launch failed"));
  expect(allocate.mock.calls[2]![0]).toEqual(store);
  expect(createEnvironment.mock.calls[0]![0]).toMatchObject({
    ...specMatching(workspace.uid, store.uid),
    actingIdentityUid: LAUNCHED_IDENTITY,
  });
  await act(async () => launchButton(container, "Retry launch").click());
  expect(createEnvironment.mock.calls[1]).toEqual(createEnvironment.mock.calls[0]);
  // Only the first attempt creates an Identity; the retries act as it.
  expect(launch).toHaveBeenCalledOnce();
  expect(allocated.size).toBe(2);
  expect(allocate).toHaveBeenCalledTimes(3);
  expect(onOpen).toHaveBeenCalledExactlyOnceWith(CREATED.name);
});

it("edits an interrupted launch as the Identity it created, which owns its Volumes", async () => {
  const { container, identities } = await pooledForm();
  await type(input(container, "Identity name"), "test-interrupted-identity");
  let refused = true;
  const allocate = vi.spyOn(environmentClient, "createVolume").mockImplementation(async ({ uid, purpose }) => {
    if (purpose === VolumePurpose.HARNESS_STORE && refused) {
      refused = false;
      throw new Error("Pool capacity exceeded");
    }
    return create(VolumeSchema, { uid });
  });
  const launch = vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  await act(async () => launchButton(container).click());
  await vi.waitFor(() => expect(container.textContent).toContain("Pool capacity exceeded"));
  await act(async () =>
    identities.at(-1)!.send({
      frame: { case: "upsert", value: { identity: { name: "test-interrupted-identity", uid: LAUNCHED_IDENTITY } } },
    })
  );
  await act(async () => launchButton(container, "Edit launch").click());
  expect(input(container, "Identity name").value).toBe("test-interrupted-identity");
  const createEnvironment = vi.spyOn(environmentClient, "createEnvironment").mockResolvedValue(CREATED);
  await act(async () => launchButton(container).click());
  expect(launch).toHaveBeenCalledOnce();
  expect(createEnvironment).toHaveBeenCalledWith(expect.objectContaining({ actingIdentityUid: LAUNCHED_IDENTITY }));
  expect(allocate.mock.calls.map(([request]) => request.identityUid)).toEqual(
    Array(allocate.mock.calls.length).fill(LAUNCHED_IDENTITY)
  );
});

it("offers only the retained Volumes of the Identity the launch acts as", async () => {
  const workspace = (uid: string, identityUid: string) =>
    create(VolumeSchema, {
      uid,
      identityUid,
      layout: VolumeLayout.DIRECTORY_TREE,
      purpose: VolumePurpose.WORKSPACE,
      backing: backing(uid),
    });
  const { container } = await render(
    UNSET_DEFAULTS,
    [GROUP_IDENTITY],
    [workspace("group-owned", GROUP_IDENTITY), workspace("other-owned", "test-other-identity")]
  );
  const offered = () =>
    ["group-owned", "other-owned"].filter(
      (uid) => container.querySelector(`button[aria-label="Select ${uid}"]`) !== null
    );
  await act(async () => volumeSource(container, "Workspace volume", "existing").click());
  // A new Identity owns no Volumes yet.
  expect(offered()).toEqual([]);
  await choose(container, "Launch preset", "test-group-preset");
  await act(async () => volumeSource(container, "Workspace volume", "existing").click());
  expect(offered()).toEqual(["group-owned"]);
});

it("offers creating a Volume in the form only for an existing Identity", async () => {
  const { container } = await render(UNSET_DEFAULTS, [GROUP_IDENTITY]);
  const creation = () =>
    [...container.querySelectorAll("summary")].some((node) => node.textContent === "Create volume");
  // A new Identity does not exist until the launch creates it, so no Volume can belong to it yet.
  expect(creation()).toBe(false);
  await choose(container, "Launch preset", "test-group-preset");
  expect(creation()).toBe(true);
});

it("checks edited byte counts against the positive int64 range without rounding", async () => {
  const { container } = await pooledForm();
  const bytes = input(container, "Capacity (bytes)");
  for (const invalid of ["0", "1.5", "9223372036854775808"]) {
    await type(bytes, invalid);
    expect(launchButton(container).disabled).toBe(true);
  }
  await type(bytes, "9223372036854775807");
  const allocate = vi
    .spyOn(environmentClient, "createVolume")
    .mockImplementation(async ({ uid }) => create(VolumeSchema, { uid }));
  vi.spyOn(environmentClient, "launchEnvironment").mockImplementation(launchedAs());
  await act(async () => launchButton(container).click());
  expect(allocate.mock.calls[1]![0].capacityBytes).toBe(9223372036854775807n);
});

it.each([VolumePurpose.WORKSPACE, VolumePurpose.HARNESS_STORE])(
  "skips the reused %s and creates only its peer",
  async (purpose) => {
    const { container } = await pooledForm(
      [
        create(VolumeSchema, {
          uid: "retained",
          identityUid: GROUP_IDENTITY,
          purpose,
          layout: VolumeLayout.DIRECTORY_TREE,
          backing: backing("claim"),
        }),
      ],
      [GROUP_IDENTITY]
    );
    await choose(container, "Launch preset", "test-group-preset");
    const allocate = vi
      .spyOn(environmentClient, "createVolume")
      .mockImplementation(async ({ uid }) => create(VolumeSchema, { uid }));
    const launch = vi.spyOn(environmentClient, "createEnvironment").mockResolvedValue(CREATED);
    const workspace = purpose === VolumePurpose.WORKSPACE;
    await act(async () =>
      volumeSource(container, workspace ? "Workspace volume" : "Harness store", "existing").click()
    );
    await act(async () => volumeButton(container, "Select retained").click());
    await act(async () => launchButton(container).click());
    expect(allocate).toHaveBeenCalledOnce();
    const created = allocate.mock.calls[0]![0];
    expect(created.purpose).toBe(workspace ? VolumePurpose.HARNESS_STORE : VolumePurpose.WORKSPACE);
    expect(launch.mock.calls[0]![0]).toMatchObject(
      workspace ? specMatching("retained", created.uid) : specMatching(created.uid, "retained")
    );
  }
);

it("creates a slot's volume only while Create new is chosen, and reuses only a picked one", async () => {
  const { container } = await pooledForm(
    [
      create(VolumeSchema, {
        uid: "retained",
        identityUid: GROUP_IDENTITY,
        purpose: VolumePurpose.WORKSPACE,
        layout: VolumeLayout.DIRECTORY_TREE,
        backing: backing("claim"),
      }),
    ],
    [GROUP_IDENTITY]
  );
  await choose(container, "Launch preset", "test-group-preset");
  const workspace = container.querySelector('[role="group"][aria-label="Workspace volume"]')!;
  expect(volumeSource(container, "Workspace volume", "new").checked).toBe(true);
  expect(workspace.textContent).toContain("Storage pool");
  await act(async () => volumeSource(container, "Workspace volume", "existing").click());
  expect(workspace.textContent).not.toContain("Storage pool");
  expect(launchButton(container).disabled).toBe(true);
  await act(async () => volumeButton(container, "Select retained").click());
  expect(launchButton(container).disabled).toBe(false);
  await act(async () => volumeSource(container, "Workspace volume", "new").click());
  expect(workspace.textContent).toContain("Storage pool");
  const allocate = vi
    .spyOn(environmentClient, "createVolume")
    .mockImplementation(async ({ uid }) => create(VolumeSchema, { uid }));
  const launch = vi.spyOn(environmentClient, "createEnvironment").mockResolvedValue(CREATED);
  await act(async () => launchButton(container).click());
  const [created, store] = allocate.mock.calls.map(([request]) => request);
  expect(created!.purpose).toBe(VolumePurpose.WORKSPACE);
  expect(launch.mock.calls[0]![0]).toMatchObject(specMatching(created!.uid, store!.uid));
});

it("requires both preset slots to reuse available volumes when no pools exist", async () => {
  const layout = VolumeLayout.DIRECTORY_TREE;
  const owned = { identityUid: GROUP_IDENTITY, layout };
  const { container } = await render(
    undefined,
    [GROUP_IDENTITY],
    [
      create(VolumeSchema, { ...owned, uid: "tree", purpose: VolumePurpose.WORKSPACE, backing: backing("workspace") }),
      create(VolumeSchema, {
        ...owned,
        uid: "store",
        purpose: VolumePurpose.HARNESS_STORE,
        backing: backing("harness"),
      }),
    ],
    []
  );
  await choose(container, "Launch preset", "test-group-preset");
  await vi.waitFor(() => expect(container.textContent).toContain("No storage pools configured"));
  expect(launchButton(container).disabled).toBe(true);
  await act(async () => volumeSource(container, "Workspace volume", "existing").click());
  await act(async () => volumeButton(container, "Select tree").click());
  expect(launchButton(container).disabled).toBe(true);
  await act(async () => volumeSource(container, "Harness store", "existing").click());
  await act(async () => volumeButton(container, "Select store").click());
  const post = vi.spyOn(environmentClient, "createEnvironment").mockResolvedValue(CREATED);
  await act(async () => launchButton(container).click());
  expect(post.mock.calls[0]![0]).toMatchObject(specMatching("tree", "store"));
});

it("opens Environment actions from a row without navigating and keeps Delete gated", async () => {
  liveEnvironmentData.opening = { environments: [readyEnvironment("context-test", "test-context-uid")] };
  const { container } = await render();
  const row = container.querySelector<HTMLTableRowElement>('tr[aria-haspopup="menu"]');
  if (!row) throw new Error("Expected a row with Environment actions");
  await act(async () => row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true })));
  const menu = document.querySelector('[role="menu"]');
  expect(menu?.textContent).toContain("Copy link");
  expect(menu?.textContent).toContain("Suspend");
  const remove = [...(menu?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') ?? [])].find((item) =>
    item.textContent?.startsWith("Delete")
  );
  expect(remove?.disabled).toBe(true);
  expect(document.querySelector('[role="dialog"]')).toBeNull();
});
