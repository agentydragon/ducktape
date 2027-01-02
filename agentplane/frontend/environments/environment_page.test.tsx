// @vitest-environment happy-dom
import {
  EnvironmentService,
  EnvironmentDescriptorSchema,
  EnvironmentConditionSchema,
  EnvironmentPhase,
  OperatingMode,
  ReadinessState,
  ResourceStatus,
} from "../../controlplane/environments/api/environment_service_pb";
import { clone, create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  AppService,
  HarnessModelOffersSchema,
  type CreateSessionRequest,
  type ListModelsResponse,
} from "../../app/api/app_service_pb";
import {
  EnvironmentPresetSchema,
  SessionPresetSchema,
  HeadlampSchema,
  TraceSearchSchema,
  type Headlamp,
  type LangfuseSearch,
  type TraceSearch,
} from "../../app/public_config_pb";
import { FeedStatus, HistoryService } from "../../history_service/api/history_service_pb";
import {
  EgressBindingDiagnosticsSchema,
  IdentitySchema,
  PolicyBindingSchema,
  PolicySetSchema,
  type PolicyBinding,
  type PolicySet,
} from "../../policy/api/policy_service_pb";

import { readyEnvironment as makeReadyEnvironment } from "./testing/environment";
import { type SessionListItem } from "../sessions/inventory";
import { TEST_REASONING_EFFORTS, testModelCatalog } from "../sessions/testing/model_catalog";
import { Code, ConnectError } from "@connectrpc/connect";
import { ActionService, type WatchActionPolicyRequest } from "../../action_service/api/action_service_pb";
import { EgressAdminService, type WatchDecisionsRequest } from "../../egress/api/egress_admin_pb";
import {
  SessionDispatcherService,
  SessionStatus_Materialization,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { rpcWatchRoute, type ServedRpcWatch } from "../testing/rpc_watch";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { rpcWatch } from "../testing/network";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { Link, MemoryRouter, Route, Routes } from "react-router";
import { afterAll, afterEach, expect, it, vi, type Mock } from "vitest";
import { streamRegistry, type StreamStatus } from "../transport/stream_status";
import { liveStream, streamOutage } from "../testing/stream_status";
import { cleanupMounted } from "../../../util/frontend/testing/react";
import { mountWithTopbar } from "../testing/topbar";
import { createAppQueryClient } from "../transport/query";

import * as environmentClient from "./client";
import { LANGFUSE_SEARCH_SETTINGS } from "../observability/langfuse_search_fixture";
import { acknowledgedQuiescingLifecycleFixture, runtimeDiagnosticsFixture } from "./testing/runtime_diagnostics";
import type { Live } from "../transport/live";
import { EnvironmentPage, EnvironmentRoute } from "./environment_page";
import type * as EnvironmentLiveModule from "./live";
import {
  EnvironmentRuntimeLifecycleMode,
  EnvironmentRuntimeLifecycleStage,
  Harness,
  HarnessState,
  ProcessState,
  SetupState,
} from "../../proto/session_pb";
import { HarnessAttachment_State } from "../../harness_host/harness_host_pb";
import { environmentDownSession, observedHostedSession, sessionListFixture } from "../sessions/testing/state";

// Rendering the full Environment route can take more than five seconds on a busy CI worker.
vi.setConfig({ testTimeout: 15_000 });

const policyWatch = vi.hoisted(() => ({
  selector: undefined as unknown,
  fence: undefined as string | undefined,
  identities: [] as unknown[] | null,
  bindings: [] as PolicyBinding[],
  sets: [] as PolicySet[],
}));

const live = vi.hoisted(
  () =>
    ({
      snapshot: {
        environmentUID: "00000000-0000-4000-8000-000000000001" as string | null,
        session_snapshot_uid: null as string | null,
        // `null` until the first snapshot arrives.
        sessionItems: [] as SessionListItem[] | { kind: "unavailable"; code: string } | null,
        bindings: [],
        updates_connected: true as boolean,
        activity_current: true as boolean,
        watch: { healthy: true, failing: {} },
      },
      health: { healthy: true, failing: {} },
      stream: {
        name: "Environment startup-test",
        connection: { phase: "live", since: 0 },
        stalled: null,
        standing: "current",
      },
    }) satisfies Live<{
      environmentUID: string | null;
      bindings: never[];
      watch: { healthy: boolean; failing: Record<string, never> };
      session_snapshot_uid: string | null;
      sessionItems: SessionListItem[] | { kind: "unavailable"; code: string } | null;
      updates_connected: boolean;
      activity_current: boolean;
    }>
);
vi.mock("../policy/watch", () => ({
  usePolicyResources: (selector: unknown, fence?: string) => {
    policyWatch.selector = selector;
    policyWatch.fence = fence;
    return {
      resources: { bindings: policyWatch.bindings, sets: policyWatch.sets },
      current: true,
      status:
        selector === undefined
          ? null
          : { name: "Policy bindings", connection: { phase: "live", since: 0 }, stalled: null, standing: "current" },
    };
  },
  useIdentities: () => ({
    identities: policyWatch.identities,
    current: true,
    status: { name: "Identities", connection: { phase: "live", since: 0 }, stalled: null, standing: "current" },
  }),
}));

vi.mock("../sessions/live", () => ({
  useSessionsLive: (listing: { environmentUID: string } | null) => ({
    snapshot: Array.isArray(live.snapshot.sessionItems)
      ? {
          sessionItems: live.snapshot.sessionItems,
          environmentUID: live.snapshot.session_snapshot_uid ?? listing?.environmentUID,
          more: false,
          updates_connected: live.snapshot.updates_connected,
          activity_current: live.snapshot.activity_current,
        }
      : null,
    stream: {
      name: "Sessions",
      connection: { phase: Array.isArray(live.snapshot.sessionItems) ? "live" : "connecting", since: 0 },
      stalled: Array.isArray(live.snapshot.sessionItems) ? null : (live.snapshot.sessionItems?.code ?? null),
      standing: "current",
    },
    health: live.health,
  }),
}));

const readyEnvironment = makeReadyEnvironment("startup-test", "00000000-0000-4000-8000-000000000001");
readyEnvironment.configuration!.preset = "test-preset";
readyEnvironment.identityUid = "test-identity-uid";
const policyIdentity = create(IdentitySchema, {
  identity: { namespace: "policies", name: "test-identity", uid: "test-identity-uid" },
});
policyWatch.identities = [policyIdentity];
const inventory = {
  snapshot: [readyEnvironment],
  health: { healthy: true, failing: {} },
  stream: liveStream("Environments"),
};
// The Environment watch reports the inventory's stream unless a case gives it its own.
const environmentWatch: { stream: StreamStatus | null } = { stream: null };
vi.mock("./live", async (importOriginal) => ({
  ...(await importOriginal<typeof EnvironmentLiveModule>()),
  useRequiredEnvironmentsLive: () => inventory,
  useEnvironmentWatch: (target: { uid: string } | undefined) => ({
    environment: inventory.snapshot.find((item) => item.uid === target?.uid) ?? null,
    stream: environmentWatch.stream ?? inventory.stream,
  }),
}));
const mutableSnapshot = live.snapshot;
const readyPod = readyEnvironment.kubernetesDiagnostics!.pod;
const readyConditions = readyEnvironment.observedState!.conditions;

let container: HTMLDivElement;
let rerender: () => Promise<void> = async () => {};
const actionPolicies: WatchActionPolicyRequest[] = [];
const egressWatches: { request: WatchDecisionsRequest; signal: AbortSignal }[] = [];
const readIdentity = vi.fn(() => ({}));
const readRuntime = vi.fn();
let diagnostics: ServedRpcWatch<typeof EnvironmentService.method.watchRuntimeDiagnostics>;
const resume = vi.fn(() => ({}));
const archiveRequests: { archive: boolean; sessionId: string }[] = [];
const readSession = vi.fn(() => {
  throw new ConnectError("no Session", Code.NotFound);
});
const readMetadata = vi.fn(() => {
  throw new ConnectError("no Session", Code.NotFound);
});
const readSummary = vi.fn(() => {
  throw new ConnectError("no summary", Code.NotFound);
});
const listSessions = vi.fn(() => ({ sessions: [] }));
/** What the resources watch sends; `null` holds it before its first frame. */
let resourcesFrame: { status: ResourceStatus } | null = null;
type CreateReply = MessageInitShape<typeof AppService.method.createSession.output>;
type CreateSession = (request: CreateSessionRequest) => CreateReply | Promise<CreateReply>;
function failedCreate(message = "stop", code = Code.InvalidArgument) {
  return vi.fn<CreateSession>(() => {
    throw new ConnectError(message, code);
  });
}
type SessionPresetInit = MessageInitShape<typeof SessionPresetSchema>;
const DEFAULT_PRESET_DEFAULTS: SessionPresetInit = {
  harness: Harness.CLAUDE,
  model: "test-model",
  reasoningEffort: "low",
};
let centralSamplerEnabled = false;
let presetDefaults: SessionPresetInit = { ...DEFAULT_PRESET_DEFAULTS };
let modelCatalogResponse: Promise<ListModelsResponse> | null = null;
let availablePolicySets: string[] = [];
const TRACE_SEARCH_SETTINGS: TraceSearch = create(TraceSearchSchema, {
  grafanaBaseUrl: "https://grafana.test.invalid",
  tempoDatasourceUid: "tempo-test",
  deploymentEnvironment: "agentplane-test",
});
let traceSearchSettings: TraceSearch | null = TRACE_SEARCH_SETTINGS;
let langfuseSearchSettings: LangfuseSearch | null = LANGFUSE_SEARCH_SETTINGS;
const HEADLAMP_SETTINGS: Headlamp = create(HeadlampSchema, {
  baseUrl: "https://headlamp.test.invalid",
  clusterName: "test-cluster",
});
let headlampSettings: Headlamp | null = HEADLAMP_SETTINGS;
afterEach(async () => {
  await cleanupMounted();
  environmentWatch.stream = null;
  inventory.stream = liveStream("Environments");
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.clearAllMocks();
  actionPolicies.length = 0;
  egressWatches.length = 0;
  archiveRequests.length = 0;
  live.snapshot.sessionItems = [];
  live.snapshot.session_snapshot_uid = null;
  resourcesFrame = null;
  readyEnvironment.observedState!.operatingMode = OperatingMode.RUNNING;
  readyEnvironment.observedState!.phase = EnvironmentPhase.RUNNING;
  readyEnvironment.kubernetesDiagnostics!.pod = readyPod;
  readyEnvironment.observedState!.conditions = readyConditions;
  readyEnvironment.observedState!.readiness!.state = ReadinessState.READY;
  readyEnvironment.identityUid = "test-identity-uid";
  readyEnvironment.uid = "00000000-0000-4000-8000-000000000001";
  mutableSnapshot.environmentUID = readyEnvironment.uid;
  inventory.snapshot = [readyEnvironment];
  sessionStorage.clear();
  rerender = async () => {};
  presetDefaults = { ...DEFAULT_PRESET_DEFAULTS };
  modelCatalogResponse = null;
  availablePolicySets = [];
  centralSamplerEnabled = false;
  traceSearchSettings = TRACE_SEARCH_SETTINGS;
  langfuseSearchSettings = LANGFUSE_SEARCH_SETTINGS;
  headlampSettings = HEADLAMP_SETTINGS;
  policyWatch.selector = undefined;
  policyWatch.fence = undefined;
  policyWatch.identities = [policyIdentity];
  policyWatch.bindings = [];
  policyWatch.sets = [];
});
afterAll(() => vi.unstubAllGlobals());

async function render({
  createSession = failedCreate(),
  claudePaused = false,
  routeNavigation = false,
  runtimeDiagnostics = async (uid: string) =>
    runtimeDiagnosticsFixture(uid, {
      environmentRuntimeBootId: "boot-visual-001",
      processes: [
        {
          processId: "process-claude-001",
          pid: 4312n,
          harness: Harness.CLAUDE,
          state: ProcessState.RUNNING,
          assignedSessionIds: ["session-ready-001"],
        },
        {
          processId: "process-codex-002",
          harness: Harness.CODEX,
          state: ProcessState.STARTING,
          assignedSessionIds: ["session-preparing-002"],
        },
      ],
    }),
}: {
  createSession?: CreateSession;
  claudePaused?: boolean;
  routeNavigation?: boolean;
  runtimeDiagnostics?: (uid: string) => Promise<ReturnType<typeof runtimeDiagnosticsFixture>>;
} = {}): Promise<ReturnType<typeof vi.fn>> {
  if (routeNavigation)
    inventory.snapshot.push(makeReadyEnvironment("other-test", "00000000-0000-4000-8000-000000000002"));
  const appMethods = AppService.method;
  const environments = EnvironmentService.method;
  const dispatcher = SessionDispatcherService.method;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(ActionService.method.watchActionPolicy, (request, signal) => {
        actionPolicies.push(request);
        return rpcWatch([], signal);
      }),
      rpcRoute(EgressAdminService.method.watchDecisions, (request, signal) => {
        egressWatches.push({ request, signal });
        return rpcWatch([{ frame: { case: "caughtUp" as const, value: {} } }], signal);
      }),
      rpcRoute(appMethods.listModels, async () => {
        if (modelCatalogResponse) return modelCatalogResponse;
        const models = [{ model: "test-model", displayName: "Test Model", reasoningEfforts: TEST_REASONING_EFFORTS }];
        const codexModels = routeNavigation
          ? [{ model: "codex-model", displayName: "Codex Model", reasoningEfforts: TEST_REASONING_EFFORTS }]
          : [];
        const catalog = testModelCatalog(claudePaused ? [] : models, claudePaused ? models : codexModels);
        if (centralSamplerEnabled) {
          catalog.harnesses.push(
            create(HarnessModelOffersSchema, { harness: Harness.CENTRAL_SAMPLER, models: ["test-model"] })
          );
        }
        return catalog;
      }),
      rpcRoute(appMethods.getEnvironmentForm, () => ({
        policySets: availablePolicySets,
        newEnvironmentDefaults: { wakeOnSend: false },
      })),
      rpcRoute(appMethods.getFrontendConfig, () => ({
        frontendConfig: {
          traceSearch: traceSearchSettings ?? undefined,
          langfuseSearch: langfuseSearchSettings ?? undefined,
          headlamp: headlampSettings ?? undefined,
        },
      })),
      rpcRoute(appMethods.listEnvironmentPresets, () => {
        const preset = create(EnvironmentPresetSchema, {
          name: "test-preset",
          sessionPreset: "test-session-preset",
        });
        const session = create(SessionPresetSchema, { harness: Harness.CLAUDE, ...presetDefaults });
        return { presets: [preset], sessionPresets: { "test-session-preset": session } };
      }),
      rpcWatchRoute(environments.watchRuntimeDiagnostics, (watch) => {
        diagnostics = watch;
        const uid = watch.request.environmentUid;
        readRuntime(uid);
        void runtimeDiagnostics(uid).then(
          (frame) => watch.send({ diagnostics: frame }),
          (error: ConnectError) => watch.refuse(error.code, error.rawMessage)
        );
      }).route,
      rpcRoute(environments.resumeEnvironment, resume),
      rpcRoute(environments.watchEnvironmentResources, ({ environmentUid }, signal) =>
        rpcWatch(resourcesFrame ? [{ ...resourcesFrame, environmentUid }] : [], signal)
      ),
      rpcRoute(environments.watchEnvironmentIdentityRecord, (_, signal) => rpcWatch([readIdentity()], signal)),
      rpcRoute(appMethods.getSessionMetadata, readMetadata),
      rpcRoute(HistoryService.method.getSessionSummary, readSummary),
      rpcRoute(HistoryService.method.findSessions, () => ({})),
      rpcRoute(dispatcher.archiveSession, ({ sessionId }) => {
        archiveRequests.push({ archive: true, sessionId });
        return {};
      }),
      rpcRoute(dispatcher.unarchiveSession, ({ sessionId }) => {
        archiveRequests.push({ archive: false, sessionId });
        return {};
      }),
      rpcRoute(dispatcher.listSessions, listSessions),
      rpcRoute(dispatcher.getSession, readSession),
      rpcRoute(appMethods.createSession, createSession),
    ])
  );
  const onOpenSession = vi.fn();
  const queryClient = createAppQueryClient();
  const app = () => (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={routeNavigation ? ["/environments/startup-test"] : undefined}>
        {routeNavigation ? (
          <>
            <Link to="/environments/other-test">Other environment</Link>
            <Routes>
              <Route path="/environments/:name" element={<EnvironmentRoute />} />
            </Routes>
          </>
        ) : (
          <EnvironmentPage name="startup-test" onBack={vi.fn()} onOpenSession={onOpenSession} />
        )}
      </MemoryRouter>
    </QueryClientProvider>
  );
  const view = await mountWithTopbar(app());
  container = view.container;
  rerender = () => view.rerender(app());
  return onOpenSession;
}

function tab(label: string): HTMLButtonElement {
  const found = [...container.querySelectorAll<HTMLButtonElement>('[role="tab"]')].find(
    (node) => node.textContent === label
  );
  if (!found) throw new Error(`Missing ${label} tab`);
  return found;
}

function newSession(): HTMLButtonElement {
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New session");
  if (!button) throw new Error("Missing new session button");
  return button;
}

function createSessionButton(): HTMLButtonElement {
  const button = [...container.querySelectorAll("button")].find((node) =>
    /Create session|Creating session/.test(node.textContent ?? "")
  );
  if (!button) throw new Error("Missing create session button");
  return button;
}

async function createSessionTooltip(): Promise<Element | null> {
  if (newSession().getAttribute("aria-expanded") !== "true") await act(async () => newSession().click());
  await act(async () => createSessionButton().parentElement!.focus());
  return document.querySelector('[role="tooltip"]');
}

/** Opens the form in place, as an operator does, and creates a Session from it. */
async function submitNewSession(): Promise<void> {
  if (newSession().getAttribute("aria-expanded") !== "true") await act(async () => newSession().click());
  await act(async () => createSessionButton().click());
}

function labeledInput(label: string): HTMLInputElement {
  const element = [...container.querySelectorAll("label")].find((node) => node.textContent === label);
  const control = element?.control;
  if (!(control instanceof HTMLInputElement)) throw new Error(`Missing ${label} input`);
  return control;
}

async function choose(label: string, value: string): Promise<void> {
  const field = labeledInput(label);
  await act(async () => field.click());
  const list = document.getElementById(field.getAttribute("aria-controls") ?? "");
  const option = [...(list?.querySelectorAll<HTMLElement>('[role="option"]') ?? [])].find(
    (node) => node.textContent === value
  );
  if (!option) throw new Error(`Missing ${value} option`);
  await act(async () => option.click());
}

it("does not join an old detail frame to a same-name replacement", async () => {
  mutableSnapshot.environmentUID = "00000000-0000-4000-8000-000000000099";
  live.snapshot.session_snapshot_uid = mutableSnapshot.environmentUID;
  live.snapshot.sessionItems = [
    sessionListFixture({ metadata: { sessionId: "old-session", name: "Old incarnation session" } }),
  ];
  await render();
  expect(container.textContent).not.toContain("Old incarnation session");
  expect(container.textContent).not.toContain("There is no environment startup-test any more.");
  expect(container.querySelector('[aria-label="Environment status: Ready"]')).not.toBeNull();
  if (newSession().getAttribute("aria-expanded") !== "true") await act(async () => newSession().click());
  expect(createSessionButton().disabled).toBe(false);
});

it("does not use an incomplete target as an environment identity", async () => {
  const uid = readyEnvironment.uid;
  readyEnvironment.uid = "";
  live.snapshot.sessionItems = [
    sessionListFixture({ metadata: { sessionId: "old-session", name: "Old incarnation session" } }),
  ];
  try {
    await render();
    expect(container.textContent).not.toContain("Old incarnation session");
    expect(createSessionButton().disabled).toBe(true);
  } finally {
    readyEnvironment.uid = uid;
  }
});

it("watches and labels policy bindings for the selected Identity", async () => {
  await render();
  await act(async () => tab("Identity").click());

  expect(actionPolicies[0]?.identityUid).toBe("test-identity-uid");
  expect(policyWatch.selector).toEqual({ case: "identityUid", value: "test-identity-uid" });
  expect(policyWatch.fence).toBe(`${readyEnvironment.uid}\0${policyIdentity.identity!.uid}`);
  expect(container.textContent).toContain("No binding names this identity.");
  expect(container.querySelector('a[href="/identities/test-identity?tab=bindings"]')?.textContent).toBe(
    "Manage Identity bindings"
  );
  expect(container.textContent).not.toContain("Grant policy sets");
});

it("shows all Identity grants without Environment revocation controls", async () => {
  const policySet = create(PolicySetSchema, {
    identity: { name: "pypi", uid: "pypi-uid" },
    generation: 1n,
    spec: { grants: [{ permission: { case: "http", value: { hosts: ["packages.example.org"] } } }] },
  });
  policyWatch.sets = [policySet];
  policyWatch.bindings = ["local-grant", "other-grant"].map((name) =>
    create(PolicyBindingSchema, {
      identity: { name, uid: `uid-${name}` },
      spec: { policySetRefs: [{ uid: "pypi-uid" }] },
      egressDiagnostics: create(EgressBindingDiagnosticsSchema, {
        resolvedSets: [{ identity: policySet.identity, generation: 1n, ruleIndices: [0] }],
      }),
    })
  );
  await render();
  await act(async () => tab("Identity").click());

  expect(container.querySelector('[aria-label="Revoke local-grant"]')).toBeNull();
  expect(container.querySelector('[aria-label="Revoke other-grant"]')).toBeNull();
  expect(container.textContent).toContain("other-grant");
  const policySetButton = Array.from(container.querySelectorAll("button")).find(
    (button) => button.textContent === "pypi"
  );
  if (!(policySetButton instanceof HTMLButtonElement)) throw new Error("Missing Environment grant PolicySet button");
  await act(async () => policySetButton.click());
  expect(container.textContent).toContain("packages.example.org");
  expect(document.body.querySelector('[role="img"][aria-label="The egress rule resolves"]')).not.toBeNull();
});

it("hides policy bindings when the bound Identity is missing", async () => {
  policyWatch.identities = [];
  await render();
  await act(async () => tab("Identity").click());

  expect(policyWatch.selector).toBeUndefined();
  expect(container.textContent).toContain("is unavailable; policy bindings are not shown.");
  expect(container.querySelector('[title^="Identity test-identity-uid"]')).not.toBeNull();
  expect(container.textContent).not.toContain("Grant policy sets");
});

it("does not show a same-name replacement's bindings or Action rules", async () => {
  policyWatch.identities = [
    create(IdentitySchema, { identity: { namespace: "policies", name: "test-identity", uid: "successor" } }),
  ];
  await render();
  await act(async () => tab("Identity").click());
  expect(policyWatch.selector).toBeUndefined();
  expect(actionPolicies).toHaveLength(0);
  expect(container.textContent).not.toContain("Manage Identity bindings");
});

it("uses the Environment's exact Identity UID for egress, even if its name has been reused", async () => {
  const replacedUid = "replacement-uid";
  policyWatch.identities = [
    create(IdentitySchema, { identity: { namespace: "policies", name: "test-identity", uid: replacedUid } }),
  ];
  readyEnvironment.identityUid = undefined;
  await render();
  await act(async () => tab("Egress log").click());
  expect(container.textContent).toContain("This Environment has no Identity, so there is no egress log to show.");
  expect(egressWatches).toHaveLength(0);

  readyEnvironment.identityUid = "test-identity-uid";
  await rerender();
  expect(egressWatches).toHaveLength(1);
  expect(egressWatches[0]?.request.filter?.scope).toEqual({ case: "identityUid", value: "test-identity-uid" });

  readyEnvironment.identityUid = replacedUid;
  await rerender();
  expect(egressWatches[0]?.signal?.aborted).toBe(true);
  expect(egressWatches[1]?.request.filter?.scope).toEqual({ case: "identityUid", value: replacedUid });
});

it("skips both policy watches when no Identity is bound", async () => {
  readyEnvironment.identityUid = undefined;
  await render();
  await act(async () => tab("Identity").click());

  expect(policyWatch.selector).toBeUndefined();
  expect(actionPolicies).toHaveLength(0);
  expect(container.textContent).toContain("This Environment has no Identity for policy bindings.");
});

it("explains when the Environment has no Identity", async () => {
  readyEnvironment.identityUid = undefined;
  policyWatch.identities = [];
  await render();
  await act(async () => tab("Identity").click());

  expect(policyWatch.selector).toBeUndefined();
  expect(container.textContent).toContain("This Environment has no Identity for policy bindings.");
  expect(container.textContent).not.toContain("Grant policy sets");
});

it("resets the creation form when navigating directly between environment routes", async () => {
  await render({ routeNavigation: true });
  await act(async () => newSession().click());
  await choose("Harness", "Codex");
  expect(labeledInput("Model").value).toBe("Codex Model");
  const instructions = container.querySelector('textarea[aria-label="Standing instructions"]');
  if (!(instructions instanceof HTMLTextAreaElement)) throw new Error("Missing instructions field");
  const setTextareaValue = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")?.set;
  if (!setTextareaValue) throw new Error("Missing native textarea value setter");
  await act(async () => {
    setTextareaValue.call(instructions, "Only for startup-test");
    instructions.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await choose("Reasoning effort", "medium");
  expect(instructions.value).toBe("Only for startup-test");

  await act(async () => container.querySelector<HTMLAnchorElement>('a[href="/environments/other-test"]')!.click());

  expect(labeledInput("Harness").value).toBe("Claude");
  expect(labeledInput("Model").value).toBe("Test Model");
  expect(labeledInput("Reasoning effort").value).toBe("low");
  const nextInstructions = container.querySelector('textarea[aria-label="Standing instructions"]');
  expect(nextInstructions).toBeInstanceOf(HTMLTextAreaElement);
  expect((nextInstructions as HTMLTextAreaElement).value).toBe("");
});

it("shows runner process and lifecycle diagnostics", async () => {
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("boot-visual-001"));
  expect(container.textContent).toContain("Snapshot read");
  expect(container.textContent).toContain("Harness processes");
  expect(container.textContent).toContain("PID 4312");
  expect(container.textContent).toContain("process-claude-001");
  expect(container.textContent).toContain("Codex");
  expect(container.textContent).toContain("Starting");
  expect(container.textContent).toContain("PID not started");
  expect(container.textContent).toContain("Assigned Sessions · session-ready-001");
  expect(container.textContent).toContain("Assigned Sessions · session-preparing-002");
});

it("does not show a fabricated ServiceAccount row in Status", async () => {
  await render();
  await act(async () => tab("Status").click());

  expect(container.querySelector('[aria-label="ServiceAccount"]')).toBeNull();
});

it("saves the wake policy from the Status tab", async () => {
  await render();
  await act(async () => tab("Status").click());
  const patch = vi.spyOn(environmentClient, "setEnvironmentWakeOnSend").mockResolvedValue(undefined);
  try {
    const wake = container.querySelector<HTMLInputElement>('input[aria-label="Wake on message for startup-test"]');
    if (!wake) throw new Error("Missing Wake on message checkbox");
    await act(async () => wake.click());

    expect(patch).toHaveBeenCalledWith(
      expect.objectContaining({ name: readyEnvironment.name, uid: readyEnvironment.uid }),
      true
    );
  } finally {
    patch.mockRestore();
  }
});

/** The Status tab's Kubernetes item with this title, which is open when its button says so. */
function kubernetesItem(title: string): HTMLButtonElement {
  const found = [...container.querySelectorAll<HTMLButtonElement>("button[aria-expanded]")].find((node) =>
    node.textContent?.startsWith(title)
  );
  if (!found) throw new Error(`Missing ${title} item`);
  return found;
}

function headlampLink(text: string): HTMLAnchorElement | undefined {
  return [...container.querySelectorAll("a")].find((a) => a.textContent === text);
}

it("links the Pod and Node on the Pod row of the Status tab into Headlamp", async () => {
  await render();
  await act(async () => Promise.resolve());
  await act(async () => tab("Status").click());

  expect(headlampLink("agentplane-test/startup-test")?.href).toBe(
    "https://headlamp.test.invalid/c/test-cluster/pods/agentplane-test/startup-test"
  );
  expect(headlampLink("test-node")?.href).toBe("https://headlamp.test.invalid/c/test-cluster/nodes/test-node");
  expect(headlampLink("VirtualMachine")).toBeUndefined();
});

it("links a VM Environment's VirtualMachine and VirtualMachineInstance on the Pod row", async () => {
  const pod = readyEnvironment.kubernetesDiagnostics!.pod!;
  const owners = pod.ownerReferences;
  pod.ownerReferences = [
    {
      apiVersion: "kubevirt.io/v1",
      kind: "VirtualMachineInstance",
      name: "startup-test",
      uid: "vmi",
      controller: true,
    },
  ] as typeof owners;
  try {
    await render();
    await act(async () => Promise.resolve());
    await act(async () => tab("Status").click());

    expect(headlampLink("VirtualMachine")?.href).toBe(
      "https://headlamp.test.invalid/c/test-cluster/customresources/virtualmachines.kubevirt.io/agentplane-test/startup-test"
    );
    expect(headlampLink("VirtualMachineInstance")?.href).toContain("virtualmachineinstances.kubevirt.io");
  } finally {
    pod.ownerReferences = owners;
  }
});

it("shows no Headlamp links on the Status tab when Headlamp is unconfigured", async () => {
  headlampSettings = null;
  await render();
  await act(async () => Promise.resolve());
  await act(async () => tab("Status").click());

  expect(headlampLink("agentplane-test/startup-test")).toBeUndefined();
});

it("opens the Kubernetes status items that have an unmet condition and no others", async () => {
  readyEnvironment.observedState!.conditions = [
    create(EnvironmentConditionSchema, {
      type: "Ready",
      status: "False",
      reason: "TestNotReady",
      observedGeneration: 9007199254740993n,
    }),
  ];
  readyEnvironment.observedState!.readiness!.state = ReadinessState.NOT_READY;
  readyEnvironment.kubernetesDiagnostics!.pod = {
    ...readyPod!,
    status: { phase: "Running", conditions: [{ type: "Ready", status: "True", reason: "TestAllMet" }] },
  };
  await render();
  await act(async () => tab("Status").click());

  expect(kubernetesItem("Environment conditions").getAttribute("aria-expanded")).toBe("true");
  expect(container.textContent).toContain("9007199254740993");
  expect(kubernetesItem("Pod conditions").getAttribute("aria-expanded")).toBe("false");
  await act(async () => kubernetesItem("Pod conditions").click());
  expect(kubernetesItem("Pod conditions").getAttribute("aria-expanded")).toBe("true");
});

it("follows the runner watch and replaces old process and Session details", async () => {
  let status = runtimeDiagnosticsFixture(readyEnvironment.uid, {
    environmentRuntimeBootId: "boot-before-refresh",
    lifecycle: acknowledgedQuiescingLifecycleFixture({
      generation: 7n,
      sessionId: "session-before-refresh",
      journalSealUid: "incarnation-before-refresh",
      journalSealCursor: 12n,
      acknowledgementCursor: 11n,
    }),
    processes: [
      {
        processId: "process-before-refresh",
        pid: 4312n,
        harness: Harness.CLAUDE,
        state: ProcessState.RUNNING,
        assignedSessionIds: ["session-before-refresh"],
      },
    ],
  });
  await render({ runtimeDiagnostics: async () => status });
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("session-before-refresh"));
  expect(container.textContent).toContain("Desired generation 7 · Progress · Flushing history");
  expect(container.textContent).toContain("Blocked at History acknowledgement");
  expect(container.textContent).toContain("Acknowledged cursor · 11 of 12 · sealed yes");

  status = runtimeDiagnosticsFixture(readyEnvironment.uid, {
    environmentRuntimeBootId: "boot-after-refresh",
    lifecycle: {
      desiredMode: EnvironmentRuntimeLifecycleMode.CLOSING,
      desiredGeneration: 8n,
      progressGeneration: 8n,
      progressAvailable: true,
      progressCurrent: true,
      stage: EnvironmentRuntimeLifecycleStage.CLOSED,
      error: "",
    },
    processes: [
      {
        processId: "process-after-refresh",
        harness: Harness.CODEX,
        state: ProcessState.STARTING,
        assignedSessionIds: ["session-after-refresh"],
      },
    ],
  });
  await act(async () => diagnostics.send({ diagnostics: status }));
  await vi.waitFor(() => expect(container.textContent).toContain("boot-after-refresh"));
  expect(container.textContent).toContain("Progress · Closed");
  expect(container.textContent).not.toContain("Blocked at History acknowledgement");
  expect(container.textContent).toContain("process-after-refresh");
  expect(container.textContent).toContain("session-after-refresh");
  expect(container.textContent).toContain("PID not started");
  expect(container.textContent).not.toContain("session-before-refresh");
  expect(container.textContent).not.toContain("process-before-refresh");
});

it("reports suspended Runtime diagnostics without a read or wake request", async () => {
  readyEnvironment.observedState!.operatingMode = OperatingMode.SUSPENDED;
  readyEnvironment.observedState!.phase = EnvironmentPhase.SUSPENDED;
  readyEnvironment.kubernetesDiagnostics!.pod = undefined;
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() =>
    expect(container.textContent).toContain("Runtime diagnostics are unavailable until it is running")
  );
  expect(readRuntime).not.toHaveBeenCalled();
  expect(resume).not.toHaveBeenCalled();
});

it.each(["environment", "incarnation", "observation", "boot"])(
  "rejects a diagnostic watch frame with invalid %s evidence",
  async (field) => {
    await render({
      runtimeDiagnostics: async (uid) => {
        const frame = runtimeDiagnosticsFixture(uid, { environmentRuntimeBootId: "unverified-boot" });
        switch (field) {
          case "environment":
            frame.environmentUid = "other";
            break;
          case "incarnation":
            frame.incarnationUid = "";
            break;
          case "observation":
            frame.observedAt = undefined;
            break;
          case "boot":
            frame.status!.environmentRuntimeBootId = "";
            break;
        }
        return frame;
      },
    });
    await act(async () => tab("Status").click());
    await vi.waitFor(() => expect(diagnosticsError()).toContain("incomplete or mismatched Runtime evidence"));
    expect(container.querySelector('[aria-label="Waiting for Runtime diagnostics"]')).not.toBeNull();
    expect(container.textContent).not.toContain("unverified-boot");
  }
);

it("waits for the Runtime diagnostics, named for their watch, while it fails", async () => {
  await render({
    runtimeDiagnostics: async () => {
      throw new ConnectError("runner connection unavailable", Code.Unavailable);
    },
  });
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(diagnosticsError()).toContain("runner connection unavailable"));
  expect(container.querySelector('[aria-label="Waiting for Runtime diagnostics"]')).not.toBeNull();
});

/** The error the Runtime diagnostics watch last failed with, as the topbar reports it. */
function diagnosticsError(): string | null {
  const status = [...streamRegistry.getStatuses().values()].find(({ name }) => name === "Runtime diagnostics");
  return status?.connection.phase === "reconnecting" ? status.connection.lastError : null;
}

it("waits for the Environment's sessions under a placeholder, not an empty table", async () => {
  live.snapshot.sessionItems = null;
  await render();
  // The table's header stays; no rows claim it is empty.
  const table = container.querySelector('[aria-label="Waiting for Sessions"]')?.closest("table");
  expect(table?.querySelector("thead")?.textContent).toContain("Last activity");
  expect(table?.querySelectorAll('tbody:not([role="status"])')).toHaveLength(0);
  live.snapshot.sessionItems = [];
  await rerender();
  expect(container.querySelector('[aria-label="Waiting for Sessions"]')).toBeNull();
  await vi.waitFor(() => expect(container.textContent).toContain("No sessions yet."));
});

it("waits for resource readings under a placeholder until the first frame says there are none", async () => {
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("boot-visual-001"));
  expect(container.querySelector('[aria-label="Waiting for Environment resources"]')).not.toBeNull();
  expect(container.textContent).not.toContain("No fresh resource readings.");
  await cleanupMounted();
  resourcesFrame = { status: ResourceStatus.UNAVAILABLE };
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("No fresh resource readings."));
  expect(container.querySelector('[aria-label="Waiting for Environment resources"]')).toBeNull();
});

it("keeps the Status tab through an Environment outage, under Last seen, with its settings held", async () => {
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("boot-visual-001"));
  const wake = () =>
    container.querySelector<HTMLInputElement>(`input[aria-label="Wake on message for ${readyEnvironment.name}"]`)!;
  expect(wake().disabled).toBe(false);
  expect(container.textContent).not.toContain("Last seen");
  environmentWatch.stream = streamOutage("Environment", "degraded");
  await rerender();
  expect(container.textContent).toContain("Last seen");
  expect(container.textContent).toContain("boot-visual-001");
  expect(wake().disabled).toBe(true);
});

it("keeps the Status tab through a Environments inventory outage, under Last seen, with its settings held", async () => {
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("boot-visual-001"));
  const wake = () =>
    container.querySelector<HTMLInputElement>(`input[aria-label="Wake on message for ${readyEnvironment.name}"]`)!;
  inventory.stream = streamOutage("Environments", "degraded");
  await rerender();
  expect(container.textContent).toContain("Last seen");
  expect(container.textContent).toContain("boot-visual-001");
  expect(wake().disabled).toBe(true);
});

it("keeps a single diagnostics watch through phase changes and stops it when leaving Status", async () => {
  readyEnvironment.observedState!.phase = EnvironmentPhase.CREATING;
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("boot-visual-001"));
  const original = diagnostics;
  const running = clone(EnvironmentDescriptorSchema, readyEnvironment);
  running.observedState!.phase = EnvironmentPhase.RUNNING;
  inventory.snapshot = [running];
  await rerender();
  expect(diagnostics).toBe(original);
  expect(container.textContent).toContain("boot-visual-001");
  await act(async () => tab("Identity").click());
  expect(original.signal.aborted).toBe(true);
});

it("reads the identity record once per incarnation, not on every status update", async () => {
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("At last check"));
  expect(readIdentity).toHaveBeenCalledTimes(1);

  const updated = clone(EnvironmentDescriptorSchema, readyEnvironment);
  updated.observedState!.conditions = [
    create(EnvironmentConditionSchema, { type: "Ready", status: "True", reason: "StatusUpdateTest" }),
  ];
  inventory.snapshot = [updated];
  await rerender();
  expect(readIdentity).toHaveBeenCalledTimes(1);
});

function createdSession(sessions: Mock<CreateSession>) {
  const request = sessions.mock.calls[0]?.[0];
  if (!request?.overrides) throw new Error("No CreateSession request with overrides");
  return { ...request, overrides: request.overrides };
}

it("keeps a model selected when the Environment loses its preset after the catalog loads", async () => {
  await render();
  await act(async () => newSession().click());
  expect(labeledInput("Model").value).toBe("Test Model");

  const updated = clone(EnvironmentDescriptorSchema, readyEnvironment);
  updated.configuration!.preset = undefined;
  inventory.snapshot = [updated];
  await rerender();
  expect(labeledInput("Model").value).toBe("Test Model");
  expect(createSessionButton().disabled).toBe(false);
});

it("preserves an Environment reasoning default through model loading and submits it on later Session launch", async () => {
  presetDefaults = { harness: Harness.CLAUDE, model: "test-model", reasoningEffort: "high" };
  const sessions = failedCreate();
  await render({ createSession: sessions });
  expect(labeledInput("Reasoning effort").value).toBe("high");
  await submitNewSession();
  expect(createdSession(sessions).overrides.reasoningEffort).toBe("high");
});

it("submits empty form values instead of restoring the Environment preset", async () => {
  presetDefaults = { harness: Harness.CLAUDE, model: "test-model", reasoningEffort: "high", instructions: "preset" };
  const catalog = testModelCatalog([{ model: "test-model", displayName: "Test Model", reasoningEfforts: [] }], []);
  modelCatalogResponse = Promise.resolve(catalog);
  const sessions = failedCreate();
  await render({ createSession: sessions });
  await act(async () => newSession().click());
  const instructions = container.querySelector('textarea[aria-label="Standing instructions"]');
  if (!(instructions instanceof HTMLTextAreaElement)) throw new Error("Missing instructions field");
  const setTextareaValue = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")?.set;
  if (!setTextareaValue) throw new Error("Missing native textarea value setter");
  await act(async () => {
    setTextareaValue.call(instructions, "");
    instructions.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await submitNewSession();
  const body = createdSession(sessions);
  expect(body.overrides.reasoningEffort).toBe("");
  expect(body.overrides.instructions).toBe("");
});

it("uses the configured preset working directory template and setup script for later Sessions", async () => {
  presetDefaults = {
    harness: Harness.CLAUDE,
    model: "test-model",
    cwd: "/state/custom/{session_id}/work",
    setupScript: "printf 'ready\\n'",
  };
  const sessions = failedCreate();
  await render({ createSession: sessions });
  await submitNewSession();
  const body = createdSession(sessions);
  expect(body.overrides.cwd).toBe("/state/custom/{session_id}/work");
  expect(body.sessionId).toMatch(/^[0-9a-f-]{36}$/);
  expect(body.environmentUid).toBe(readyEnvironment.uid);
  expect(body.identityUid).toBe("test-identity-uid");
  expect(body.overrides.setupScriptOverride.value).toBe("printf 'ready\\n'");
});

it("uses observed Dispatcher setup activity in the Session status", async () => {
  live.snapshot.sessionItems = [
    sessionListFixture({
      metadata: { sessionId: "legacy" },
      summary: { attached: { harnessState: HarnessState.STOPPED, setupState: undefined } },
      session: observedHostedSession("legacy", { harnessState: HarnessAttachment_State.DETACHED }),
    }),
    sessionListFixture({
      metadata: { sessionId: "prepared" },
      summary: { attached: { harnessState: HarnessState.RUNNING, setupState: SetupState.SUCCEEDED } },
      session: observedHostedSession("prepared"),
    }),
    sessionListFixture({
      metadata: { sessionId: "preparing" },
      summary: { attached: { harnessState: HarnessState.STOPPED, setupState: SetupState.RUNNING } },
      session: observedHostedSession("preparing", {
        harnessState: HarnessAttachment_State.DETACHED,
        setup: SetupState.RUNNING,
      }),
    }),
    sessionListFixture({
      metadata: { sessionId: "broken" },
      summary: { attached: { harnessState: HarnessState.STOPPED, setupState: SetupState.FAILED } },
      session: observedHostedSession("broken", {
        harnessState: HarnessAttachment_State.DETACHED,
        setup: SetupState.FAILED,
      }),
    }),
  ];
  const sessions = failedCreate();
  await render({ createSession: sessions });
  const row = (id: string) =>
    [...container.querySelectorAll("tbody tr")].find((candidate) => candidate.textContent?.includes(id));
  await vi.waitFor(() => expect(row("broken")).toBeDefined());
  expect(row("legacy")?.textContent).not.toContain("Setup");
  expect(row("prepared")?.textContent).not.toContain("Setup");
  expect(sessionStatus("legacy")).toBe("Harness not attached");
  expect(sessionStatus("prepared")).toBe("Harness attached · ready for input");
  expect(sessionStatus("preparing")).toBe("Setup script running");
  expect(sessionStatus("broken")).toBe("Setup script failed");
  expect(listSessions).not.toHaveBeenCalled();
  expect(readSession).not.toHaveBeenCalled();
  expect(sessions).not.toHaveBeenCalled();
});

it("lets a later Session override the preset reasoning default locally", async () => {
  presetDefaults = { harness: Harness.CLAUDE, model: "test-model", reasoningEffort: "high" };
  const sessions = failedCreate();
  await render({ createSession: sessions });
  await choose("Reasoning effort", "medium");
  await submitNewSession();
  expect(createdSession(sessions).overrides.reasoningEffort).toBe("medium");
});

/** The status a Session row's indicator states. */
function sessionStatus(name: string): string | null | undefined {
  const row = [...container.querySelectorAll("tbody tr")].find((candidate) => candidate.textContent?.includes(name));
  return row?.querySelector('[role="img"]')?.getAttribute("aria-label");
}

/** Mantine portals a Menu's dropdown onto `document.body`, so its items live outside `container`. */
function menuItem(text: string): HTMLElement {
  const item = [...document.querySelectorAll('[role="menuitem"]')].find((node) => node.textContent === text);
  if (!(item instanceof HTMLElement)) throw new Error(`Missing menu item ${text}`);
  return item;
}

async function openEnvironmentActionsMenuForTraceSearch(): Promise<HTMLButtonElement> {
  live.snapshot.sessionItems = [sessionListFixture({ metadata: { sessionId: "existing-session" } })];
  await render();
  await act(async () => Promise.resolve());

  const button = container.querySelector<HTMLButtonElement>('[aria-label="More Environment actions"]');
  if (!button) throw new Error("Missing Environment actions menu");
  await act(async () => button.click());
  return button;
}

async function openSessionActionsMenu(sessionId: string): Promise<void> {
  const button = [...container.querySelectorAll<HTMLButtonElement>("button")].find(
    (node) => node.getAttribute("aria-label") === `More actions for ${sessionId}`
  );
  if (!button) throw new Error(`Missing Session actions menu for ${sessionId}`);
  await act(async () => button.click());
}

it("keeps retained History Sessions visible through ready to suspended with no runner inventory read", async () => {
  const retained = sessionListFixture({
    metadata: { sessionId: "retained-session", name: "Previously active session" },
    summary: {
      feedStatus: FeedStatus.ACTIVE,
      foldedThrough: 12n,
      attached: {
        harnessState: HarnessState.STOPPED,
        activeTurnId: "",
        setupState: SetupState.SUCCEEDED,
        lastCursor: 12n,
      },
    },
    session: observedHostedSession("retained-session", { activeTurnId: "turn-last-seen" }),
  });
  live.snapshot.sessionItems = [retained];
  const sessions = failedCreate();
  await render({ createSession: sessions });
  expect(container.textContent).toContain("Previously active session");
  expect(createSessionButton().disabled).toBe(false);
  expect(sessionStatus("Previously active session")).toBe("Turn running");
  const actionButton = () =>
    [...container.querySelectorAll("button")].find(
      (node) => node.getAttribute("aria-label") === "More actions for retained-session"
    );
  const activeMenuButton = actionButton();
  if (!activeMenuButton) throw new Error("Missing retained Session actions menu");
  await act(async () => activeMenuButton.click());
  expect((menuItem("Wait for the active turn to finish before archiving") as HTMLButtonElement).disabled).toBe(true);
  await act(async () => activeMenuButton.click());

  readyEnvironment.observedState!.operatingMode = OperatingMode.SUSPENDED;
  readyEnvironment.observedState!.phase = EnvironmentPhase.SUSPENDED;
  readyEnvironment.kubernetesDiagnostics!.pod = undefined;
  live.snapshot.sessionItems = [
    sessionListFixture({
      metadata: retained.metadata,
      summary: retained.summary,
      session: environmentDownSession("retained-session"),
    }),
  ];
  await rerender();

  const retainedRow = () =>
    [...container.querySelectorAll("tbody tr")].find((candidate) =>
      candidate.textContent?.includes("Previously active session")
    );
  expect(retainedRow()).toBeDefined();
  expect(sessionStatus("Previously active session")).toBe("Environment suspended");
  expect(container.textContent).toContain("New sessions need a ready Environment");
  expect(createSessionButton().disabled).toBe(true);
  expect((await createSessionTooltip())?.textContent).toContain("Resume it or enable wake on send");
  expect(listSessions).not.toHaveBeenCalled();
  expect(readSession).not.toHaveBeenCalled();
  expect(sessions).not.toHaveBeenCalled();

  readyEnvironment.configuration!.wakeOnSend = true;
  await rerender();
  expect(container.textContent).toContain("Creating a session will wake the Environment.");
  expect(createSessionButton().disabled).toBe(false);
  expect(listSessions).not.toHaveBeenCalled();
  expect(readSession).not.toHaveBeenCalled();
  expect(sessions).not.toHaveBeenCalled();

  readyEnvironment.configuration!.wakeOnSend = false;
  await rerender();
  expect(createSessionButton().disabled).toBe(true);

  // History outlives the Environment row itself. Removing the Environment must not hide authored Sessions.
  mutableSnapshot.environmentUID = null;
  inventory.snapshot = [];
  await rerender();
  expect(retainedRow()).toBeDefined();

  live.snapshot.sessionItems = [
    sessionListFixture({
      metadata: retained.metadata,
      summary: {
        ...retained.summary,
        attached: { ...retained.summary.attached!, harnessState: HarnessState.RUNNING, activeTurnId: "turn-last-seen" },
      },
      session: observedHostedSession("retained-session", { harnessState: HarnessAttachment_State.DETACHED }),
    }),
  ];
  await rerender();
  const stoppedMenuButton = actionButton();
  if (!stoppedMenuButton) throw new Error("Missing retained Session actions menu after Environment deletion");
  await act(async () => stoppedMenuButton.click());
  await act(async () => menuItem("Archive").click());
  live.snapshot.sessionItems = [
    sessionListFixture({
      metadata: { ...retained.metadata, archived: true },
      summary: { ...retained.summary, attached: { ...retained.summary.attached!, harnessState: HarnessState.RUNNING } },
      session: observedHostedSession("retained-session", { harnessState: HarnessAttachment_State.DETACHED }),
    }),
  ];
  await rerender();
  expect(retainedRow()).toBeUndefined();
  await act(async () => labeledInput("Show archived").click());
  expect(retainedRow()).toBeDefined();
});

it("creates one Session from a second click before the form re-renders", async () => {
  const sessions = vi.fn<CreateSession>(() => new Promise<never>(() => undefined));
  await render({ createSession: sessions });
  if (newSession().getAttribute("aria-expanded") !== "true") await act(async () => newSession().click());
  const create = createSessionButton();
  await act(async () => {
    create.click();
    create.click();
  });
  await vi.waitFor(() => expect(sessions).toHaveBeenCalled());
  expect(sessions.mock.calls).toHaveLength(1);
});

it("shows creation progress, prevents duplicate clicks, and does not retry failed Creates", async () => {
  let fail!: (error: ConnectError) => void;
  const pending = new Promise<never>((_, reject) => {
    fail = reject;
  });
  const sessions = vi.fn<CreateSession>(() => pending);
  const onOpenSession = await render({ createSession: sessions });
  await submitNewSession();
  expect(createSessionButton().textContent).toContain("Creating session");
  expect(createSessionButton().disabled).toBe(true);
  expect((await createSessionTooltip())?.textContent).toContain("A session is being created");
  await act(async () => createSessionButton().click());
  expect(sessions.mock.calls).toHaveLength(1);
  await act(async () => fail(new ConnectError("session refused", Code.InvalidArgument)));
  expect(createSessionButton().disabled).toBe(true);
  expect((await createSessionTooltip())?.textContent).toContain("Check its status");
  expect(container.textContent).toContain("session refused");
  expect(container.textContent).toContain("Check this attempt before creating another session.");
  expect(onOpenSession).not.toHaveBeenCalled();
});

it("explains model catalog loading and an empty catalog on the disabled create button", async () => {
  presetDefaults = {};
  let deliverCatalog!: (response: ListModelsResponse) => void;
  modelCatalogResponse = new Promise((resolve) => {
    deliverCatalog = resolve;
  });
  await render();
  await act(async () => newSession().click());
  expect(createSessionButton().disabled).toBe(true);
  expect((await createSessionTooltip())?.textContent).toContain("Waiting for the model catalog");
  await act(async () => deliverCatalog(testModelCatalog([], [])));
  expect(createSessionButton().disabled).toBe(true);
  expect((await createSessionTooltip())?.textContent).toContain("No models are available");
});

function button(label: string): HTMLButtonElement {
  const found = [...container.querySelectorAll("button")].find((node) => node.textContent?.includes(label));
  if (!found) throw new Error(`Missing button ${label}`);
  return found;
}

it("does not retry a Create the placement owner has not reported", async () => {
  const sessions = failedCreate("connection lost", Code.Unavailable);
  const onOpenSession = await render({ createSession: sessions });
  await submitNewSession();
  const first = createdSession(sessions);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBe(first.sessionId);
  await act(async () => button("Check Session status").click());
  expect(onOpenSession).not.toHaveBeenCalled();
  expect(container.textContent).toContain("The Session isn’t visible yet");
  expect(sessions.mock.calls).toHaveLength(1);
  expect(readMetadata).toHaveBeenCalled();
  expect(readSummary).toHaveBeenCalled();
  expect(readSession).toHaveBeenCalled();
});

it("recovers a lost Create from its Session without sending a second Create", async () => {
  const sessions = failedCreate("connection lost", Code.Unavailable);
  const onOpenSession = await render({ createSession: sessions });
  await submitNewSession();
  const first = createdSession(sessions);
  live.snapshot.sessionItems = [sessionListFixture({ metadata: { sessionId: first.sessionId } })];
  await act(async () => button("Check Session status").click());
  expect(onOpenSession).toHaveBeenCalledWith(first.sessionId);
  expect(sessions.mock.calls).toHaveLength(1);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
});

it("resolves an accepted Session from the live matching Session projection exactly once", async () => {
  const sessions = vi.fn<CreateSession>(({ sessionId }) => {
    return {
      session: {
        sessionId,
        placement: {
          kind: {
            case: "environmentHosted",
            value: {
              environmentUid: readyEnvironment.uid,
              harness: Harness.CODEX,
            },
          },
        },
        status: { materialization: SessionStatus_Materialization.WAITING, reason: "waiting for owner" },
      },
    };
  });
  const onOpenSession = await render({ createSession: sessions });
  await submitNewSession();
  const sessionId = createdSession(sessions).sessionId;
  expect(container.textContent).toContain("Waiting for the placement owner");
  expect(onOpenSession).not.toHaveBeenCalled();

  live.snapshot.sessionItems = [sessionListFixture({ metadata: { sessionId: sessionId } })];
  await rerender();
  expect(onOpenSession).toHaveBeenCalledTimes(1);
  expect(onOpenSession).toHaveBeenCalledWith(sessionId);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
  expect(sessions.mock.calls).toHaveLength(1);

  await rerender();
  expect(onOpenSession).toHaveBeenCalledTimes(1);
});

it("resumes a persisted pending Session when its matching Session is already projected after remount", async () => {
  const sessionId = "recovered-open-session";
  sessionStorage.setItem("agentplane:pending-create:startup-test", sessionId);
  live.snapshot.sessionItems = [sessionListFixture({ metadata: { sessionId: sessionId } })];
  const sessions = failedCreate();

  const onOpenSession = await render({ createSession: sessions });
  await vi.waitFor(() => expect(onOpenSession).toHaveBeenCalledWith(sessionId));
  expect(onOpenSession).toHaveBeenCalledTimes(1);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
  expect(sessions.mock.calls).toHaveLength(0);
});

it("does not resolve a pending Session from an unrelated Session or clear it on manual navigation", async () => {
  const sessionId = "pending-session";
  const otherSessionId = "other-session";
  sessionStorage.setItem("agentplane:pending-create:startup-test", sessionId);
  live.snapshot.sessionItems = [sessionListFixture({ metadata: { sessionId: otherSessionId } })];
  const onOpenSession = await render();

  expect(onOpenSession).not.toHaveBeenCalled();
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBe(sessionId);
  await act(async () => {
    const row = [...container.querySelectorAll("button")].find((candidate) => candidate.textContent === otherSessionId);
    if (!(row instanceof HTMLButtonElement)) throw new Error("Missing unrelated Session row");
    row.click();
  });
  expect(onOpenSession).toHaveBeenCalledWith(otherSessionId);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBe(sessionId);
});

it("reload retains only the Session ID, never the Create spec or setup", async () => {
  const sessions = failedCreate("connection lost", Code.Unavailable);
  await render({ createSession: sessions });
  await submitNewSession();
  const original = createdSession(sessions);
  expect(original.overrides).toBeDefined();
  expect(sessionStorage.length).toBe(1);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBe(original.sessionId);
  await cleanupMounted();
  await render({ createSession: sessions });
  expect(container.querySelector(`a[href="/sessions/${original.sessionId}"]`)).not.toBeNull();
  expect(createSessionButton().disabled).toBe(true);
  expect(button("Forget attempt; Session creation may still complete")).toBeTruthy();
  await act(async () => button("Check Session status").click());
  expect(sessions.mock.calls).toHaveLength(1);
  await act(async () => button("Forget attempt").click());
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
  expect(createSessionButton().disabled).toBe(false);
});

it("opens the client-minted Session ID returned by CreateSession", async () => {
  let publicId = "";
  const sessions = vi.fn<CreateSession>(({ sessionId }) => {
    publicId = sessionId;
    live.snapshot.sessionItems = [sessionListFixture({ metadata: { sessionId: publicId } })];
    return {
      session: {
        sessionId: publicId,
        placement: {
          kind: {
            case: "environmentHosted",
            value: {
              environmentUid: readyEnvironment.uid,
              harness: Harness.CODEX,
            },
          },
        },
        status: { materialization: SessionStatus_Materialization.ACCEPTED },
      },
    };
  });
  const onOpenSession = await render({ createSession: sessions });
  await submitNewSession();
  expect(onOpenSession).toHaveBeenCalledWith(publicId);
  expect(createdSession(sessions).sessionId).toBe(publicId);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
});

it("hides an archived Session by default, reveals it via Show archived, and unarchives it", async () => {
  live.snapshot.sessionItems = [sessionListFixture({ metadata: { sessionId: "existing-session", archived: true } })];
  await render();
  expect(container.textContent).not.toContain("existing-session");

  await act(async () => labeledInput("Show archived").click());
  expect(container.textContent).toContain("existing-session");

  const menuButton = [...container.querySelectorAll("button")].find(
    (node) => node.getAttribute("aria-label") === "More actions for existing-session"
  );
  if (!menuButton) throw new Error("Missing per-session actions menu");
  await act(async () => menuButton.click());
  await act(async () => menuItem("Unarchive").click());

  expect(archiveRequests).toEqual([{ archive: false, sessionId: "existing-session" }]);
});

it("allows archiving an idle Session while its harness is running", async () => {
  live.snapshot.sessionItems = [
    sessionListFixture({
      metadata: { sessionId: "existing-session" },
      summary: { attached: { harnessState: HarnessState.RUNNING } },
    }),
  ];
  await render();
  const menuButton = [...container.querySelectorAll("button")].find(
    (node) => node.getAttribute("aria-label") === "More actions for existing-session"
  );
  if (!menuButton) throw new Error("Missing per-session actions menu");
  await act(async () => menuButton.click());
  const archiveItem = menuItem("Archive");
  expect(archiveItem).toBeInstanceOf(HTMLButtonElement);
  expect((archiveItem as HTMLButtonElement).disabled).toBe(false);
  await act(async () => archiveItem.click());
  expect(archiveRequests).toEqual([{ archive: true, sessionId: "existing-session" }]);
});

it.each([
  [
    observedHostedSession("existing-session", { activeTurnId: "turn-1" }),
    "Wait for the active turn to finish before archiving",
  ],
  [
    observedHostedSession("existing-session", { pendingCommands: 1 }),
    "Wait for pending commands to finish before archiving",
  ],
  [
    observedHostedSession("existing-session", { setup: SetupState.RUNNING }),
    "Wait for setup to finish before archiving",
  ],
  [
    observedHostedSession("existing-session", { harnessState: HarnessAttachment_State.STARTING }),
    "Wait for the harness to start before archiving",
  ],
  [undefined, "Wait for Session activity to be known before archiving"],
] as const)("blocks archiving when Dispatcher Session work is visible: %o", async (session, reason) => {
  live.snapshot.sessionItems = [
    sessionListFixture({
      metadata: { sessionId: "existing-session" },
      summary: { attached: { harnessState: HarnessState.RUNNING, activeTurnId: "history-only-turn" } },
      session,
    }),
  ];
  await render();
  const menuButton = [...container.querySelectorAll("button")].find(
    (node) => node.getAttribute("aria-label") === "More actions for existing-session"
  );
  if (!menuButton) throw new Error("Missing per-session actions menu");
  await act(async () => menuButton.click());
  expect((menuItem(reason) as HTMLButtonElement).disabled).toBe(true);
});

it("defaults new sessions to an offered harness while retaining existing Claude sessions", async () => {
  live.snapshot.sessionItems = [
    sessionListFixture({ metadata: { sessionId: "old-session", name: "Existing Claude" } }),
  ];
  presetDefaults = { harness: Harness.CODEX, model: "test-model" };
  const sessions = failedCreate("Launch recorded", Code.Unavailable);
  await render({ createSession: sessions, claudePaused: true });
  expect(container.textContent).toContain("Existing Claude");
  const harness = labeledInput("Harness");
  expect(harness.value).toBe("Codex");
  await act(async () => harness.click());
  const claude = [...document.querySelectorAll<HTMLElement>('[role="option"]')].find(
    (option) => option.textContent === "Claude (no models offered)"
  );
  expect(claude?.hasAttribute("data-combobox-disabled")).toBe(true);
  await act(async () => claude!.click());
  expect(harness.value).toBe("Codex");
  await act(async () => harness.click());
  await submitNewSession();
  const body = createdSession(sessions);
  expect(body.overrides.placementOverride).toMatchObject({
    case: "placement",
    value: {
      kind: {
        case: "environmentHosted",
        value: { environmentUid: readyEnvironment.uid, harness: Harness.CODEX },
      },
    },
  });
});

it("reports a refused suspend from the topbar on the page", async () => {
  await render();
  const suspend = vi
    .spyOn(environmentClient, "suspendEnvironment")
    .mockRejectedValue(new Error("Test suspend refused"));
  const button = container.querySelector<HTMLButtonElement>('[aria-label="Suspend"]');
  if (!button) throw new Error("Missing Suspend button");
  await act(async () => button.click());

  await vi.waitFor(() => expect(container.querySelector('[role="alert"]')?.textContent).toBe("Test suspend refused"));
  expect(suspend).toHaveBeenCalledWith(
    expect.objectContaining({ name: readyEnvironment.name, uid: readyEnvironment.uid })
  );
});

it("keeps lifecycle controls when Session summaries are unavailable", async () => {
  live.snapshot.sessionItems = { kind: "unavailable", code: "UNAUTHENTICATED" };
  await render();
  expect(container.querySelector('[aria-label="Suspend"]')).not.toBeNull();
  expect(container.querySelector('[aria-label="More Environment actions"]')).not.toBeNull();
  expect(container.textContent).toContain("Session summaries are unavailable (UNAUTHENTICATED)");
});

it("keeps the creation form closed until asked, and keeps what was entered when it is closed again", async () => {
  await render();
  expect(newSession().getAttribute("aria-expanded")).toBe("false");
  await act(async () => newSession().click());
  expect(newSession().getAttribute("aria-expanded")).toBe("true");
  await choose("Reasoning effort", "medium");

  await act(async () => newSession().click());
  expect(newSession().getAttribute("aria-expanded")).toBe("false");
  await act(async () => newSession().click());
  expect(labeledInput("Reasoning effort").value).toBe("medium");
});

it("preserves the new Session draft when switching Environment tabs", async () => {
  presetDefaults = { ...DEFAULT_PRESET_DEFAULTS, reasoningEffort: "high" };
  await render();
  await act(async () => newSession().click());
  expect(labeledInput("Reasoning effort").value).toBe("high");
  await choose("Reasoning effort", "medium");

  await act(async () => tab("Status").click());
  expect(tab("Status").getAttribute("aria-selected")).toBe("true");
  await act(async () => tab("Sessions").click());
  expect(newSession().getAttribute("aria-expanded")).toBe("true");
  expect(labeledInput("Reasoning effort").value).toBe("medium");
});

it("offers Delete in the actions menu only for a suspended Environment", async () => {
  await render();
  const deleteItem = () => {
    const item = [...document.querySelectorAll('[role="menuitem"]')].find((node) =>
      node.textContent?.startsWith("Delete")
    );
    if (!(item instanceof HTMLButtonElement)) throw new Error("Missing Delete menu item");
    return item;
  };
  const menuButton = container.querySelector<HTMLButtonElement>('[aria-label="More Environment actions"]');
  if (!menuButton) throw new Error("Missing Environment actions menu");
  await act(async () => menuButton.click());
  expect(deleteItem().disabled).toBe(true);
  expect(deleteItem().textContent).toContain("Suspend the Environment before deleting it");
  await act(async () => menuButton.click());

  readyEnvironment.observedState!.operatingMode = OperatingMode.SUSPENDED;
  readyEnvironment.observedState!.phase = EnvironmentPhase.SUSPENDED;
  readyEnvironment.kubernetesDiagnostics!.pod = undefined;
  await rerender();
  await act(async () => menuButton.click());
  expect(deleteItem().disabled).toBe(false);
  await act(async () => deleteItem().click());
  expect(document.body.textContent).toContain("Delete startup-test?");
  const deleted = vi.spyOn(environmentClient, "deleteEnvironment").mockResolvedValue(undefined);
  // The confirmation belongs to the incarnation originally selected, even if its name is reused.
  readyEnvironment.uid = "00000000-0000-4000-8000-000000000099";
  mutableSnapshot.environmentUID = readyEnvironment.uid;
  await rerender();
  const confirm = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
    (button) => button.textContent === "Delete"
  );
  if (!confirm) throw new Error("Missing delete confirmation");
  await act(async () => confirm.click());
  expect(deleted).toHaveBeenCalledWith(
    expect.objectContaining({
      name: "startup-test",
      uid: "00000000-0000-4000-8000-000000000001",
    })
  );
});

it("links the Environment and its Sessions to their scoped Grafana trace searches", async () => {
  const environmentMenuButton = await openEnvironmentActionsMenuForTraceSearch();
  const environmentLink = menuItem("Environment traces Grafana");
  expect(environmentLink).toBeInstanceOf(HTMLAnchorElement);
  expect(new URL((environmentLink as HTMLAnchorElement).href).searchParams.get("panes")).toContain(
    String.raw`.environment.uid = \"00000000-0000-4000-8000-000000000001\"`
  );
  const langfuseLink = menuItem("Identity LLM traces Langfuse");
  expect(langfuseLink).toBeInstanceOf(HTMLAnchorElement);
  expect(new URL((langfuseLink as HTMLAnchorElement).href).searchParams.get("filter")).toBe(
    "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.identity;=;test-identity," +
      "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid;=;test-identity-uid"
  );
  await act(async () => environmentMenuButton.click());

  await openSessionActionsMenu("existing-session");
  const sessionLink = menuItem("Session traces Grafana");
  expect(sessionLink).toBeInstanceOf(HTMLAnchorElement);
  expect((sessionLink as HTMLAnchorElement).target).toBe("_blank");
  expect(new URL((sessionLink as HTMLAnchorElement).href).searchParams.get("panes")).toContain("span.session.id");
});

it("links the Environment's Pod and Node into Headlamp", async () => {
  const environmentMenuButton = await openEnvironmentActionsMenuForTraceSearch();
  expect((menuItem("Pod Headlamp") as HTMLAnchorElement).href).toBe(
    "https://headlamp.test.invalid/c/test-cluster/pods/agentplane-test/startup-test"
  );
  expect((menuItem("Node Headlamp") as HTMLAnchorElement).href).toBe(
    "https://headlamp.test.invalid/c/test-cluster/nodes/test-node"
  );
  await act(async () => environmentMenuButton.click());
});

it("hides Headlamp links when the app leaves Headlamp unconfigured", async () => {
  headlampSettings = null;
  const environmentMenuButton = await openEnvironmentActionsMenuForTraceSearch();
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) => node.textContent?.includes("Headlamp"))
  ).toBe(false);
  await act(async () => environmentMenuButton.click());
});

it("hides Environment Langfuse links without the bound Identity UID", async () => {
  readyEnvironment.identityUid = undefined;
  const environmentMenuButton = await openEnvironmentActionsMenuForTraceSearch();
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) =>
      node.textContent?.includes("Identity LLM traces Langfuse")
    )
  ).toBe(false);
  await act(async () => environmentMenuButton.click());
});

it("hides trace links when the app leaves trace search unconfigured", async () => {
  traceSearchSettings = null;
  const environmentMenuButton = await openEnvironmentActionsMenuForTraceSearch();
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) =>
      node.textContent?.includes("Environment traces Grafana")
    )
  ).toBe(false);
  await act(async () => environmentMenuButton.click());

  await openSessionActionsMenu("existing-session");
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) =>
      node.textContent?.includes("Session traces Grafana")
    )
  ).toBe(false);
});

it("hides Langfuse links independently when Langfuse search is unconfigured", async () => {
  langfuseSearchSettings = null;
  const environmentMenuButton = await openEnvironmentActionsMenuForTraceSearch();
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) =>
      node.textContent?.includes("LLM traces Langfuse")
    )
  ).toBe(false);
  await act(async () => environmentMenuButton.click());
});

it("keeps Dispatcher activity current while History Session updates are not being heard", async () => {
  live.snapshot.sessionItems = [
    sessionListFixture({
      metadata: { sessionId: "quiet", name: "Quiet session" },
      summary: { feedStatus: FeedStatus.ACTIVE, attached: { harnessState: HarnessState.RUNNING } },
    }),
  ];
  mutableSnapshot.updates_connected = false;
  try {
    await render();
    expect(sessionStatus("Quiet session")).toBe("Harness attached · ready for input");
  } finally {
    mutableSnapshot.updates_connected = true;
  }
});

it("does not show a previous incarnation's Sessions after same-name Environment replacement", async () => {
  live.snapshot.session_snapshot_uid = readyEnvironment.uid;
  live.snapshot.sessionItems = [sessionListFixture({ metadata: { sessionId: "old-session", name: "Old Session" } })];
  await render();
  expect(container.textContent).toContain("Old Session");
  await act(async () => {
    readyEnvironment.uid = "00000000-0000-4000-8000-000000000099";
    await rerender();
  });
  expect(container.textContent).not.toContain("Old Session");
});

it("launches a configured central sampler while preserving the native offerings", async () => {
  centralSamplerEnabled = true;
  presetDefaults = { harness: Harness.CENTRAL_SAMPLER, model: "test-model", setupScript: "echo executor-setup" };
  const sessions = failedCreate("Launch recorded", Code.Unavailable);
  await render({ createSession: sessions });
  expect(labeledInput("Harness").value).toBe("Central sampler");
  expect((container.querySelector('[aria-label="Session setup script"]') as HTMLTextAreaElement).value).toBe(
    "echo executor-setup"
  );
  await submitNewSession();
  const body = createdSession(sessions);
  expect(body.overrides.placementOverride).toMatchObject({
    case: "placement",
    value: {
      kind: {
        case: "centralSamplerV1",
        value: { executorEnvironmentUid: readyEnvironment.uid },
      },
    },
  });
  expect(body.overrides.setupScriptOverride.value).toBe("echo executor-setup");
});
