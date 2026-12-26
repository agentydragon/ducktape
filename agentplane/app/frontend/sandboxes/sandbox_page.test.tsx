// @vitest-environment happy-dom
import {
  EnvironmentService,
  EnvironmentDescriptorSchema,
  EnvironmentPhase,
  OperatingMode,
  ReadinessState,
  ResourceStatus,
} from "../../../controlplane/environments/v1/environment_service_pb";
import { clone, create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  AppService,
  HarnessModelOffersSchema,
  type CreateSessionRequest,
  type ListModelsResponse,
} from "../../app_service_pb";
import {
  SandboxPresetSchema,
  ThreadPresetSchema,
  HeadlampSchema,
  TraceSearchSchema,
  type Headlamp,
  type LangfuseSearch,
  type TraceSearch,
} from "../../public_config_pb";
import { FeedStatus, HistoryService } from "../../../history_service/api/history/history_service_pb";
import {
  EgressBindingDiagnosticsSchema,
  IdentitySchema,
  PolicyBindingSchema,
  PolicySetSchema,
  type PolicyBinding,
  type PolicySet,
} from "../../../policy/v1/policy_service_pb";

import { readySandbox as makeReadySandbox } from "../testing/sandbox";
import type { ThreadView } from "../sessions/client";
import { TEST_REASONING_EFFORTS, testModelCatalog } from "../sessions/testing/model_catalog";
import { Code, ConnectError } from "@connectrpc/connect";
import { ActionService, type WatchActionPolicyRequest } from "../../../action_service/api/contracts/action_service_pb";
import { EgressAdmin, type WatchDecisionsRequest } from "../../../egress/api/admin/egress_admin_pb";
import {
  SessionDispatcher,
  SessionStatus_Materialization,
} from "../../../controlplane/session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { rpcWatchRoute, type ServedRpcWatch } from "../testing/rpc_watch";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { rpcWatch } from "../testing/network";
import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { Link, MemoryRouter, Route, Routes } from "react-router";
import { afterAll, afterEach, expect, it, vi, type Mock } from "vitest";
import { streamRegistry, type StreamStatus } from "../transport/stream_status";
import { liveStream, streamOutage } from "../testing/stream_status";
import { cleanupMounted } from "../../../../util/frontend/testing/react";
import { mountWithTopbar } from "../testing/topbar";
import { createAppQueryClient } from "../transport/query";

import * as sandboxClient from "./client";
import { ServiceAccountIdentitySchema } from "../../../proto/identity_pb";
import { LANGFUSE_SEARCH_SETTINGS } from "../observability/langfuse_search_fixture";
import { acknowledgedQuiescingLifecycleFixture, runtimeDiagnosticsFixture } from "../testing/runtime_diagnostics";
import type { Live } from "../transport/live";
import { SandboxPage, SandboxRoute } from "./sandbox_page";
import type * as SandboxLiveModule from "./live";
import {
  EnvironmentRuntimeLifecycleMode,
  EnvironmentRuntimeLifecycleStage,
  Harness,
  HarnessState,
  ProcessState,
  SetupState,
} from "../../../proto/session_pb";
import { HarnessAttachment_State } from "../../../harness_host/harness_host_pb";
import { environmentDownSession, observedHostedSession, threadView } from "../sessions/testing/state";

// Rendering the full Sandbox route can take more than five seconds on a busy CI worker.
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
        sandbox_uid: "00000000-0000-4000-8000-000000000001" as string | null,
        thread_snapshot_uid: null as string | null,
        // `null` until the first snapshot arrives.
        threads: [] as ThreadView[] | { kind: "unavailable"; code: string } | null,
        bindings: [],
        updates_connected: true as boolean,
        activity_current: true as boolean,
        watch: { healthy: true, failing: {} },
      },
      health: { healthy: true, failing: {} },
      stream: {
        name: "Sandbox startup-test",
        connection: { phase: "live", since: 0 },
        stalled: null,
        standing: "current",
      },
    }) satisfies Live<{
      sandbox_uid: string | null;
      bindings: never[];
      watch: { healthy: boolean; failing: Record<string, never> };
      thread_snapshot_uid: string | null;
      threads: ThreadView[] | { kind: "unavailable"; code: string } | null;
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
  useThreadsLive: (listing: { sandboxUID: string } | null) => ({
    snapshot: Array.isArray(live.snapshot.threads)
      ? {
          threads: live.snapshot.threads,
          sandbox_uid: live.snapshot.thread_snapshot_uid ?? listing?.sandboxUID,
          more: false,
          updates_connected: live.snapshot.updates_connected,
          activity_current: live.snapshot.activity_current,
        }
      : null,
    stream: {
      name: "Threads",
      connection: { phase: Array.isArray(live.snapshot.threads) ? "live" : "connecting", since: 0 },
      stalled: Array.isArray(live.snapshot.threads) ? null : (live.snapshot.threads?.code ?? null),
      standing: "current",
    },
    health: live.health,
  }),
}));

const readySandbox = makeReadySandbox("startup-test", "00000000-0000-4000-8000-000000000001");
readySandbox.executionAccount = undefined;
readySandbox.configuration!.preset = "test-preset";
readySandbox.identityName = "test-identity";
readySandbox.identityUid = "test-identity-uid";
const policyIdentity = create(IdentitySchema, {
  identity: { namespace: "policies", name: "test-identity", uid: "test-identity-uid" },
});
policyWatch.identities = [policyIdentity];
const inventory = {
  snapshot: [readySandbox],
  health: { healthy: true, failing: {} },
  stream: liveStream("Sandboxes"),
};
// The Environment watch reports the inventory's stream unless a case gives it its own.
const environmentWatch: { stream: StreamStatus | null } = { stream: null };
vi.mock("./live", async (importOriginal) => ({
  ...(await importOriginal<typeof SandboxLiveModule>()),
  useRequiredSandboxesLive: () => inventory,
  useEnvironmentWatch: (target: { uid: string } | undefined) => ({
    environment: inventory.snapshot.find((item) => item.uid === target?.uid) ?? null,
    stream: environmentWatch.stream ?? inventory.stream,
  }),
}));
const mutableSnapshot = live.snapshot;
const readyPod = readySandbox.kubernetesDiagnostics!.pod;
const readyStatus = readySandbox.kubernetesDiagnostics!.recordStatus;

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
  throw new ConnectError("no Thread", Code.NotFound);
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
type ThreadPresetInit = MessageInitShape<typeof ThreadPresetSchema>;
const DEFAULT_PRESET_DEFAULTS: ThreadPresetInit = {
  harness: Harness.CLAUDE,
  model: "test-model",
  reasoningEffort: "low",
};
let centralSamplerEnabled = false;
let presetDefaults: ThreadPresetInit = { ...DEFAULT_PRESET_DEFAULTS };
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
  inventory.stream = liveStream("Sandboxes");
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.clearAllMocks();
  actionPolicies.length = 0;
  egressWatches.length = 0;
  archiveRequests.length = 0;
  live.snapshot.threads = [];
  live.snapshot.thread_snapshot_uid = null;
  resourcesFrame = null;
  readySandbox.observedState!.operatingMode = OperatingMode.RUNNING;
  readySandbox.observedState!.phase = EnvironmentPhase.RUNNING;
  readySandbox.kubernetesDiagnostics!.pod = readyPod;
  readySandbox.kubernetesDiagnostics!.recordStatus = readyStatus;
  readySandbox.observedState!.readiness!.state = ReadinessState.READY;
  readySandbox.identityName = "test-identity";
  readySandbox.identityUid = "test-identity-uid";
  readySandbox.executionAccount = undefined;
  readySandbox.uid = "00000000-0000-4000-8000-000000000001";
  mutableSnapshot.sandbox_uid = readySandbox.uid;
  inventory.snapshot = [readySandbox];
  sessionStorage.clear();
  rerender = async () => {};
  readySandbox.configuration!.binding = undefined;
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
  if (routeNavigation) inventory.snapshot.push(makeReadySandbox("other-test", "00000000-0000-4000-8000-000000000002"));
  const appMethods = AppService.method;
  const environments = EnvironmentService.method;
  const dispatcher = SessionDispatcher.method;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(ActionService.method.watchActionPolicy, (request, signal) => {
        actionPolicies.push(request);
        return rpcWatch([], signal);
      }),
      rpcRoute(EgressAdmin.method.watchDecisions, (request, signal) => {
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
      rpcRoute(appMethods.getSandboxForm, () => ({
        policySets: availablePolicySets,
        newSandboxDefaults: { wakeOnSend: false },
      })),
      rpcRoute(appMethods.getFrontendConfig, () => ({
        frontendConfig: {
          traceSearch: traceSearchSettings ?? undefined,
          langfuseSearch: langfuseSearchSettings ?? undefined,
          headlamp: headlampSettings ?? undefined,
        },
      })),
      rpcRoute(appMethods.listSandboxPresets, () => {
        const preset = create(SandboxPresetSchema, {
          name: "test-preset",
          title: "Test preset",
          template: "runner",
          threadPreset: "test-thread-preset",
        });
        const thread = create(ThreadPresetSchema, { harness: Harness.CLAUDE, ...presetDefaults });
        return { presets: [preset], threadPresets: { "test-thread-preset": thread } };
      }),
      rpcWatchRoute(environments.watchRuntimeDiagnostics, (watch) => {
        diagnostics = watch;
        const uid = watch.request.environmentUid;
        readRuntime(uid);
        void runtimeDiagnostics(uid).then(
          (frame) => watch.send(frame),
          (error: ConnectError) => watch.refuse(error.code, error.rawMessage)
        );
      }).route,
      rpcRoute(environments.resumeEnvironment, resume),
      rpcRoute(environments.watchEnvironmentResources, ({ environmentUid }, signal) =>
        rpcWatch(resourcesFrame ? [{ ...resourcesFrame, environmentUid }] : [], signal)
      ),
      rpcRoute(environments.watchEnvironmentIdentityRecord, (_, signal) => rpcWatch([readIdentity()], signal)),
      rpcRoute(appMethods.getThreadMetadata, readMetadata),
      rpcRoute(HistoryService.method.getSessionSummary, readSummary),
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
  const onOpenThread = vi.fn();
  const queryClient = createAppQueryClient();
  const app = () => (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={routeNavigation ? ["/sandboxes/startup-test"] : undefined}>
        {routeNavigation ? (
          <>
            <Link to="/sandboxes/other-test">Other sandbox</Link>
            <Routes>
              <Route path="/sandboxes/:name" element={<SandboxRoute />} />
            </Routes>
          </>
        ) : (
          <SandboxPage name="startup-test" onBack={vi.fn()} onOpenThread={onOpenThread} />
        )}
      </MemoryRouter>
    </QueryClientProvider>
  );
  const view = await mountWithTopbar(app());
  container = view.container;
  rerender = () => view.rerender(app());
  return onOpenThread;
}

function tab(label: string): HTMLButtonElement {
  const found = [...container.querySelectorAll<HTMLButtonElement>('[role="tab"]')].find(
    (node) => node.textContent === label
  );
  if (!found) throw new Error(`Missing ${label} tab`);
  return found;
}

function newThread(): HTMLButtonElement {
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent === "New thread");
  if (!button) throw new Error("Missing new thread button");
  return button;
}

function createThreadButton(): HTMLButtonElement {
  const button = [...container.querySelectorAll("button")].find((node) =>
    /Create thread|Creating thread/.test(node.textContent ?? "")
  );
  if (!button) throw new Error("Missing create thread button");
  return button;
}

async function createThreadTooltip(): Promise<Element | null> {
  if (newThread().getAttribute("aria-expanded") !== "true") await act(async () => newThread().click());
  await act(async () => createThreadButton().parentElement!.focus());
  return document.querySelector('[role="tooltip"]');
}

/** Opens the form in place, as an operator does, and creates a Thread from it. */
async function submitNewThread(): Promise<void> {
  if (newThread().getAttribute("aria-expanded") !== "true") await act(async () => newThread().click());
  await act(async () => createThreadButton().click());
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
  mutableSnapshot.sandbox_uid = "00000000-0000-4000-8000-000000000099";
  live.snapshot.thread_snapshot_uid = mutableSnapshot.sandbox_uid;
  live.snapshot.threads = [threadView({ metadata: { threadId: "old-thread", name: "Old incarnation thread" } })];
  await render();
  expect(container.textContent).not.toContain("Old incarnation thread");
  expect(container.textContent).not.toContain("There is no sandbox startup-test any more.");
  expect(container.querySelector('[aria-label="Sandbox status: Ready"]')).not.toBeNull();
  if (newThread().getAttribute("aria-expanded") !== "true") await act(async () => newThread().click());
  expect(createThreadButton().disabled).toBe(false);
});

it("does not use an incomplete target as an environment identity", async () => {
  const uid = readySandbox.uid;
  readySandbox.uid = "";
  live.snapshot.threads = [threadView({ metadata: { threadId: "old-thread", name: "Old incarnation thread" } })];
  try {
    await render();
    expect(container.textContent).not.toContain("Old incarnation thread");
    expect(createThreadButton().disabled).toBe(true);
  } finally {
    readySandbox.uid = uid;
  }
});

it("watches and labels policy bindings for the selected Identity", async () => {
  await render();
  await act(async () => tab("Identity").click());

  expect(actionPolicies[0]?.subject).toBeUndefined();
  expect(actionPolicies[0]?.identityUid).toBe("test-identity-uid");
  expect(policyWatch.selector).toEqual({ case: "identityUid", value: "test-identity-uid" });
  expect(policyWatch.fence).toBe(`${readySandbox.uid}\0${policyIdentity.identity!.uid}`);
  expect(container.textContent).toContain("No binding names this identity.");
  expect(container.querySelector('a[href="/identities/test-identity?tab=bindings"]')?.textContent).toBe(
    "Manage Identity bindings"
  );
  expect(container.textContent).not.toContain("Grant policy sets");
  expect(container.textContent).not.toContain("No binding names this ServiceAccount.");
});

it("shows all Identity grants without Sandbox revocation controls", async () => {
  const policySet = create(PolicySetSchema, {
    identity: { name: "pypi", uid: "pypi-uid" },
    generation: 1n,
    spec: { rules: [{ type: "egress", hosts: ["packages.example.org"] }] },
  });
  policyWatch.sets = [policySet];
  policyWatch.bindings = [
    ["local-grant", readySandbox.uid],
    ["other-grant", "other-uid"],
  ].map(([name, uid]) =>
    create(PolicyBindingSchema, {
      identity: { name, uid: `uid-${name}` },
      spec: { policySetRefs: [{ name: "pypi", uid: "pypi-uid" }] },
      egressDiagnostics: create(EgressBindingDiagnosticsSchema, {
        resolvedSets: [{ identity: policySet.identity, generation: 1n, ruleIndices: [0] }],
      }),
      ownerReferences: [
        { apiVersion: "agentplane.allegedly.works/v1alpha1", kind: "Sandbox", name: readySandbox.name, uid },
      ],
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
  if (!(policySetButton instanceof HTMLButtonElement)) throw new Error("Missing Sandbox grant PolicySet button");
  await act(async () => policySetButton.click());
  expect(container.textContent).toContain("packages.example.org");
  expect(container.textContent).toContain("resolves for egress");
});

it("does not fall back to a ServiceAccount when the bound Identity is missing", async () => {
  policyWatch.identities = [];
  readySandbox.executionAccount = create(ServiceAccountIdentitySchema, {
    account: { namespace: "agentplane", name: "stale-fallback" },
    uid: "stale-fallback-uid",
  });
  await render();
  await act(async () => tab("Identity").click());

  expect(policyWatch.selector).toBeUndefined();
  expect(container.textContent).toContain("Identity test-identity is unavailable; policy bindings are not shown.");
  expect(container.textContent).not.toContain("stale-fallback");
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

it("uses the Sandbox's exact Identity UID for egress, even if its name has been reused", async () => {
  const replacedUid = "replacement-uid";
  policyWatch.identities = [
    create(IdentitySchema, { identity: { namespace: "policies", name: "test-identity", uid: replacedUid } }),
  ];
  readySandbox.identityUid = undefined;
  await render();
  await act(async () => tab("Egress log").click());
  expect(container.textContent).toContain("The egress log requires a verified Sandbox Identity binding.");
  expect(egressWatches).toHaveLength(0);

  readySandbox.identityUid = "test-identity-uid";
  await rerender();
  expect(egressWatches).toHaveLength(1);
  expect(egressWatches[0]?.request.filter?.scope).toEqual({ case: "identityUid", value: "test-identity-uid" });

  readySandbox.identityUid = replacedUid;
  await rerender();
  expect(egressWatches[0]?.signal?.aborted).toBe(true);
  expect(egressWatches[1]?.request.filter?.scope).toEqual({ case: "identityUid", value: replacedUid });
});

it("skips both policy watches even with a legacy execution account when no Identity is bound", async () => {
  readySandbox.identityName = undefined;
  readySandbox.executionAccount = create(ServiceAccountIdentitySchema, {
    account: { namespace: "agentplane", name: "legacy-sandbox" },
    uid: "legacy-account-uid",
  });
  await render();
  await act(async () => tab("Identity").click());

  expect(policyWatch.selector).toBeUndefined();
  expect(actionPolicies).toHaveLength(0);
  expect(container.textContent).toContain("This Sandbox has no Identity for policy bindings.");
});

it("explains when the Sandbox has neither an Identity nor a legacy execution account", async () => {
  readySandbox.identityName = undefined;
  readySandbox.executionAccount = undefined;
  policyWatch.identities = [];
  await render();
  await act(async () => tab("Identity").click());

  expect(policyWatch.selector).toBeUndefined();
  expect(container.textContent).toContain("This Sandbox has no Identity for policy bindings.");
  expect(container.textContent).not.toContain("Grant policy sets");
});

it("resets the creation form when navigating directly between sandbox routes", async () => {
  await render({ routeNavigation: true });
  await act(async () => newThread().click());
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

  await act(async () => container.querySelector<HTMLAnchorElement>('a[href="/sandboxes/other-test"]')!.click());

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
  const patch = vi.spyOn(sandboxClient, "setEnvironmentWakeOnSend").mockResolvedValue(undefined);
  try {
    const wake = container.querySelector<HTMLInputElement>('input[aria-label="Wake on message for startup-test"]');
    if (!wake) throw new Error("Missing Wake on message checkbox");
    await act(async () => wake.click());

    expect(patch).toHaveBeenCalledWith(
      expect.objectContaining({ name: readySandbox.name, uid: readySandbox.uid }),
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

it("links a VM Sandbox's VirtualMachine and VirtualMachineInstance on the Pod row", async () => {
  const pod = readySandbox.kubernetesDiagnostics!.pod!;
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
  readySandbox.kubernetesDiagnostics!.recordStatus = {
    conditions: [{ type: "Ready", status: "False", reason: "TestNotReady" }],
  };
  readySandbox.observedState!.readiness!.state = ReadinessState.NOT_READY;
  readySandbox.kubernetesDiagnostics!.pod = {
    ...readyPod!,
    status: { phase: "Running", conditions: [{ type: "Ready", status: "True", reason: "TestAllMet" }] },
  };
  await render();
  await act(async () => tab("Status").click());

  expect(kubernetesItem("Sandbox conditions").getAttribute("aria-expanded")).toBe("true");
  expect(kubernetesItem("Pod conditions").getAttribute("aria-expanded")).toBe("false");
  await act(async () => kubernetesItem("Pod conditions").click());
  expect(kubernetesItem("Pod conditions").getAttribute("aria-expanded")).toBe("true");
});

it("follows the runner watch and replaces old process and Session details", async () => {
  let status = runtimeDiagnosticsFixture(readySandbox.uid, {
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

  status = runtimeDiagnosticsFixture(readySandbox.uid, {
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
  await act(async () => diagnostics.send(status));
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
  readySandbox.observedState!.operatingMode = OperatingMode.SUSPENDED;
  readySandbox.observedState!.phase = EnvironmentPhase.SUSPENDED;
  readySandbox.kubernetesDiagnostics!.pod = undefined;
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

it("waits for the Sandbox's threads under a placeholder, not an empty table", async () => {
  live.snapshot.threads = null;
  await render();
  // The table's header stays; no rows claim it is empty.
  const table = container.querySelector('[aria-label="Waiting for Threads"]')?.closest("table");
  expect(table?.querySelector("thead")?.textContent).toContain("Last activity");
  expect(table?.querySelectorAll('tbody:not([role="status"])')).toHaveLength(0);
  live.snapshot.threads = [];
  await rerender();
  expect(container.querySelector('[aria-label="Waiting for Threads"]')).toBeNull();
  expect(container.textContent).toContain("No threads yet.");
});

it("waits for resource readings under a placeholder until the first frame says there are none", async () => {
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("boot-visual-001"));
  expect(container.querySelector('[aria-label="Waiting for Sandbox resources"]')).not.toBeNull();
  expect(container.textContent).not.toContain("No fresh resource readings.");
  await cleanupMounted();
  resourcesFrame = { status: ResourceStatus.UNAVAILABLE };
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("No fresh resource readings."));
  expect(container.querySelector('[aria-label="Waiting for Sandbox resources"]')).toBeNull();
});

it("keeps the Status tab through an Environment outage, under Last seen, with its settings held", async () => {
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("boot-visual-001"));
  const wake = () =>
    container.querySelector<HTMLInputElement>(`input[aria-label="Wake on message for ${readySandbox.name}"]`)!;
  expect(wake().disabled).toBe(false);
  expect(container.textContent).not.toContain("Last seen");
  environmentWatch.stream = streamOutage("Environment", "degraded");
  await rerender();
  expect(container.textContent).toContain("Last seen");
  expect(container.textContent).toContain("boot-visual-001");
  expect(wake().disabled).toBe(true);
});

it("keeps the Status tab through a Sandboxes inventory outage, under Last seen, with its settings held", async () => {
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("boot-visual-001"));
  const wake = () =>
    container.querySelector<HTMLInputElement>(`input[aria-label="Wake on message for ${readySandbox.name}"]`)!;
  inventory.stream = streamOutage("Sandboxes", "degraded");
  await rerender();
  expect(container.textContent).toContain("Last seen");
  expect(container.textContent).toContain("boot-visual-001");
  expect(wake().disabled).toBe(true);
});

it("keeps a single diagnostics watch through phase changes and stops it when leaving Status", async () => {
  readySandbox.observedState!.phase = EnvironmentPhase.CREATING;
  await render();
  await act(async () => tab("Status").click());
  await vi.waitFor(() => expect(container.textContent).toContain("boot-visual-001"));
  const original = diagnostics;
  const running = clone(EnvironmentDescriptorSchema, readySandbox);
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

  const updated = clone(EnvironmentDescriptorSchema, readySandbox);
  updated.kubernetesDiagnostics!.recordStatus = {
    conditions: [{ type: "Ready", status: "True", reason: "StatusUpdateTest" }],
  };
  inventory.snapshot = [updated];
  await rerender();
  expect(readIdentity).toHaveBeenCalledTimes(1);
});

function createdSession(sessions: Mock<CreateSession>) {
  const request = sessions.mock.calls[0]?.[0];
  if (!request?.spec) throw new Error("No CreateSession request with a spec");
  return { ...request, spec: request.spec };
}

it("keeps a model selected when the Sandbox loses its preset after the catalog loads", async () => {
  await render();
  await act(async () => newThread().click());
  expect(labeledInput("Model").value).toBe("Test Model");

  const updated = clone(EnvironmentDescriptorSchema, readySandbox);
  updated.configuration!.preset = undefined;
  inventory.snapshot = [updated];
  await rerender();
  expect(labeledInput("Model").value).toBe("Test Model");
  expect(createThreadButton().disabled).toBe(false);
});

it("preserves a Sandbox reasoning default through model loading and submits it on later Thread launch", async () => {
  presetDefaults = { harness: Harness.CLAUDE, model: "test-model", reasoningEffort: "high" };
  const sessions = failedCreate();
  await render({ createSession: sessions });
  expect(labeledInput("Reasoning effort").value).toBe("high");
  await submitNewThread();
  expect(createdSession(sessions).spec.reasoningEffort).toBe("high");
});

it("submits empty form values instead of restoring the Sandbox preset", async () => {
  presetDefaults = { harness: Harness.CLAUDE, model: "test-model", reasoningEffort: "high", instructions: "preset" };
  const catalog = testModelCatalog([{ model: "test-model", displayName: "Test Model", reasoningEfforts: [] }], []);
  modelCatalogResponse = Promise.resolve(catalog);
  const sessions = failedCreate();
  await render({ createSession: sessions });
  await act(async () => newThread().click());
  const instructions = container.querySelector('textarea[aria-label="Standing instructions"]');
  if (!(instructions instanceof HTMLTextAreaElement)) throw new Error("Missing instructions field");
  const setTextareaValue = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")?.set;
  if (!setTextareaValue) throw new Error("Missing native textarea value setter");
  await act(async () => {
    setTextareaValue.call(instructions, "");
    instructions.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await submitNewThread();
  const body = createdSession(sessions);
  expect(body.spec.reasoningEffort).toBe("");
  expect(body.spec.instructions).toBe("");
});

it("uses the configured preset working directory template and setup script for later Threads", async () => {
  presetDefaults = {
    harness: Harness.CLAUDE,
    model: "test-model",
    cwd: "/state/custom/{session_id}/work",
    setupScript: "printf 'ready\\n'",
  };
  const sessions = failedCreate();
  await render({ createSession: sessions });
  await submitNewThread();
  const body = createdSession(sessions);
  expect(body.spec.cwd).toBe("/state/custom/{session_id}/work");
  expect(body.sessionId).toMatch(/^[0-9a-f-]{36}$/);
  expect(body.environmentUid).toBe(readySandbox.uid);
  expect(body.identityUid).toBe("test-identity-uid");
  expect(body.setupScript?.kind.value).toBe("printf 'ready\\n'");
});

it("uses observed Dispatcher setup activity in the Thread status", async () => {
  live.snapshot.threads = [
    threadView({
      metadata: { threadId: "legacy" },
      summary: { attached: { harnessState: HarnessState.STOPPED, setupState: undefined } },
      session: observedHostedSession("legacy", { harnessState: HarnessAttachment_State.DETACHED }),
    }),
    threadView({
      metadata: { threadId: "prepared" },
      summary: { attached: { harnessState: HarnessState.RUNNING, setupState: SetupState.SUCCEEDED } },
      session: observedHostedSession("prepared"),
    }),
    threadView({
      metadata: { threadId: "preparing" },
      summary: { attached: { harnessState: HarnessState.STOPPED, setupState: SetupState.RUNNING } },
      session: observedHostedSession("preparing", {
        harnessState: HarnessAttachment_State.DETACHED,
        setup: SetupState.RUNNING,
      }),
    }),
    threadView({
      metadata: { threadId: "broken" },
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

it("lets a later Thread override the preset reasoning default locally", async () => {
  presetDefaults = { harness: Harness.CLAUDE, model: "test-model", reasoningEffort: "high" };
  const sessions = failedCreate();
  await render({ createSession: sessions });
  await choose("Reasoning effort", "medium");
  await submitNewThread();
  expect(createdSession(sessions).spec.reasoningEffort).toBe("medium");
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

async function openSandboxActionsMenuForTraceSearch(): Promise<HTMLButtonElement> {
  live.snapshot.threads = [threadView({ metadata: { threadId: "existing-session" } })];
  await render();
  await act(async () => Promise.resolve());

  const button = container.querySelector<HTMLButtonElement>('[aria-label="More Sandbox actions"]');
  if (!button) throw new Error("Missing Sandbox actions menu");
  await act(async () => button.click());
  return button;
}

async function openThreadActionsMenu(threadId: string): Promise<void> {
  const button = [...container.querySelectorAll<HTMLButtonElement>("button")].find(
    (node) => node.getAttribute("aria-label") === `More actions for ${threadId}`
  );
  if (!button) throw new Error(`Missing Thread actions menu for ${threadId}`);
  await act(async () => button.click());
}

it("keeps retained History Threads visible through ready to suspended with no runner inventory read", async () => {
  const retained = threadView({
    metadata: { threadId: "retained-session", name: "Previously active thread" },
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
  live.snapshot.threads = [retained];
  const sessions = failedCreate();
  await render({ createSession: sessions });
  expect(container.textContent).toContain("Previously active thread");
  expect(createThreadButton().disabled).toBe(false);
  expect(sessionStatus("Previously active thread")).toBe("Turn running");
  const actionButton = () =>
    [...container.querySelectorAll("button")].find(
      (node) => node.getAttribute("aria-label") === "More actions for retained-session"
    );
  const activeMenuButton = actionButton();
  if (!activeMenuButton) throw new Error("Missing retained Thread actions menu");
  await act(async () => activeMenuButton.click());
  expect((menuItem("Wait for the active turn to finish before archiving") as HTMLButtonElement).disabled).toBe(true);
  await act(async () => activeMenuButton.click());

  readySandbox.observedState!.operatingMode = OperatingMode.SUSPENDED;
  readySandbox.observedState!.phase = EnvironmentPhase.SUSPENDED;
  readySandbox.kubernetesDiagnostics!.pod = undefined;
  live.snapshot.threads = [
    threadView({
      metadata: retained.metadata,
      summary: retained.summary,
      session: environmentDownSession("retained-session"),
    }),
  ];
  await rerender();

  const retainedRow = () =>
    [...container.querySelectorAll("tbody tr")].find((candidate) =>
      candidate.textContent?.includes("Previously active thread")
    );
  expect(retainedRow()).toBeDefined();
  expect(sessionStatus("Previously active thread")).toBe("Environment down · Sandbox suspended");
  expect(container.textContent).toContain("New threads need a ready Sandbox");
  expect(createThreadButton().disabled).toBe(true);
  expect((await createThreadTooltip())?.textContent).toContain("Resume it or enable wake on send");
  expect(listSessions).not.toHaveBeenCalled();
  expect(readSession).not.toHaveBeenCalled();
  expect(sessions).not.toHaveBeenCalled();

  readySandbox.configuration!.wakeOnSend = true;
  await rerender();
  expect(container.textContent).toContain("Creating a thread will wake the Sandbox.");
  expect(createThreadButton().disabled).toBe(false);
  expect(listSessions).not.toHaveBeenCalled();
  expect(readSession).not.toHaveBeenCalled();
  expect(sessions).not.toHaveBeenCalled();

  readySandbox.configuration!.wakeOnSend = false;
  await rerender();
  expect(createThreadButton().disabled).toBe(true);

  // History outlives the Sandbox row itself. Removing the Sandbox must not hide authored Threads.
  mutableSnapshot.sandbox_uid = null;
  inventory.snapshot = [];
  await rerender();
  expect(retainedRow()).toBeDefined();

  live.snapshot.threads = [
    threadView({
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
  if (!stoppedMenuButton) throw new Error("Missing retained Thread actions menu after Sandbox deletion");
  await act(async () => stoppedMenuButton.click());
  await act(async () => menuItem("Archive").click());
  live.snapshot.threads = [
    threadView({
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
  if (newThread().getAttribute("aria-expanded") !== "true") await act(async () => newThread().click());
  const create = createThreadButton();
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
  const onOpenThread = await render({ createSession: sessions });
  await submitNewThread();
  expect(createThreadButton().textContent).toContain("Creating thread");
  expect(createThreadButton().disabled).toBe(true);
  expect((await createThreadTooltip())?.textContent).toContain("A thread is being created");
  await act(async () => createThreadButton().click());
  expect(sessions.mock.calls).toHaveLength(1);
  await act(async () => fail(new ConnectError("session refused", Code.InvalidArgument)));
  expect(createThreadButton().disabled).toBe(true);
  expect((await createThreadTooltip())?.textContent).toContain("Check its status");
  expect(container.textContent).toContain("session refused");
  expect(container.textContent).toContain("Check this attempt before creating another thread.");
  expect(onOpenThread).not.toHaveBeenCalled();
});

it("explains model catalog loading and an empty catalog on the disabled create button", async () => {
  presetDefaults = {};
  let deliverCatalog!: (response: ListModelsResponse) => void;
  modelCatalogResponse = new Promise((resolve) => {
    deliverCatalog = resolve;
  });
  await render();
  await act(async () => newThread().click());
  expect(createThreadButton().disabled).toBe(true);
  expect((await createThreadTooltip())?.textContent).toContain("Waiting for the model catalog");
  await act(async () => deliverCatalog(testModelCatalog([], [])));
  expect(createThreadButton().disabled).toBe(true);
  expect((await createThreadTooltip())?.textContent).toContain("No models are available");
});

function button(label: string): HTMLButtonElement {
  const found = [...container.querySelectorAll("button")].find((node) => node.textContent?.includes(label));
  if (!found) throw new Error(`Missing button ${label}`);
  return found;
}

it("does not retry a Create the placement owner has not reported", async () => {
  const sessions = failedCreate("connection lost", Code.Unavailable);
  const onOpenThread = await render({ createSession: sessions });
  await submitNewThread();
  const first = createdSession(sessions);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBe(first.sessionId);
  await act(async () => button("Check Session status").click());
  expect(onOpenThread).not.toHaveBeenCalled();
  expect(container.textContent).toContain("No runner Thread or Session is visible yet");
  expect(sessions.mock.calls).toHaveLength(1);
  expect(readMetadata).toHaveBeenCalled();
  expect(readSummary).toHaveBeenCalled();
  expect(readSession).toHaveBeenCalled();
});

it("recovers a lost Create from its Thread without sending a second Create", async () => {
  const sessions = failedCreate("connection lost", Code.Unavailable);
  const onOpenThread = await render({ createSession: sessions });
  await submitNewThread();
  const first = createdSession(sessions);
  live.snapshot.threads = [threadView({ metadata: { threadId: first.sessionId } })];
  await act(async () => button("Check Session status").click());
  expect(onOpenThread).toHaveBeenCalledWith(first.sessionId);
  expect(sessions.mock.calls).toHaveLength(1);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
});

it("resolves an accepted Session from the live matching Thread projection exactly once", async () => {
  const sessions = vi.fn<CreateSession>(({ sessionId }) => {
    return {
      session: {
        sessionId,
        placement: {
          kind: {
            case: "environmentHosted",
            value: {
              environment: { name: "startup-test", uid: readySandbox.uid },
              harness: Harness.CODEX,
            },
          },
        },
        status: { materialization: SessionStatus_Materialization.WAITING, reason: "waiting for owner" },
      },
    };
  });
  const onOpenThread = await render({ createSession: sessions });
  await submitNewThread();
  const sessionId = createdSession(sessions).sessionId;
  expect(container.textContent).toContain("Waiting for the placement owner");
  expect(onOpenThread).not.toHaveBeenCalled();

  live.snapshot.threads = [threadView({ metadata: { threadId: sessionId } })];
  await rerender();
  expect(onOpenThread).toHaveBeenCalledTimes(1);
  expect(onOpenThread).toHaveBeenCalledWith(sessionId);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
  expect(sessions.mock.calls).toHaveLength(1);

  await rerender();
  expect(onOpenThread).toHaveBeenCalledTimes(1);
});

it("resumes a persisted pending Session when its matching Thread is already projected after remount", async () => {
  const sessionId = "recovered-open-session";
  sessionStorage.setItem("agentplane:pending-create:startup-test", sessionId);
  live.snapshot.threads = [threadView({ metadata: { threadId: sessionId } })];
  const sessions = failedCreate();

  const onOpenThread = await render({ createSession: sessions });
  await vi.waitFor(() => expect(onOpenThread).toHaveBeenCalledWith(sessionId));
  expect(onOpenThread).toHaveBeenCalledTimes(1);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
  expect(sessions.mock.calls).toHaveLength(0);
});

it("does not resolve a pending Session from an unrelated Thread or clear it on manual navigation", async () => {
  const sessionId = "pending-session";
  const otherSessionId = "other-session";
  sessionStorage.setItem("agentplane:pending-create:startup-test", sessionId);
  live.snapshot.threads = [threadView({ metadata: { threadId: otherSessionId } })];
  const onOpenThread = await render();

  expect(onOpenThread).not.toHaveBeenCalled();
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBe(sessionId);
  await act(async () => {
    const row = [...container.querySelectorAll("button")].find((candidate) => candidate.textContent === otherSessionId);
    if (!(row instanceof HTMLButtonElement)) throw new Error("Missing unrelated Session row");
    row.click();
  });
  expect(onOpenThread).toHaveBeenCalledWith(otherSessionId);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBe(sessionId);
});

it("reload retains only the Session ID, never the Create spec or bootstrap", async () => {
  const sessions = failedCreate("connection lost", Code.Unavailable);
  await render({ createSession: sessions });
  await submitNewThread();
  const original = createdSession(sessions);
  expect(original.spec).toBeDefined();
  expect(sessionStorage.length).toBe(1);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBe(original.sessionId);
  await cleanupMounted();
  await render({ createSession: sessions });
  expect(container.textContent).toContain(original.sessionId);
  expect(createThreadButton().disabled).toBe(true);
  expect(button("Forget attempt; Session creation may still complete")).toBeTruthy();
  await act(async () => button("Check Session status").click());
  expect(sessions.mock.calls).toHaveLength(1);
  await act(async () => button("Forget attempt").click());
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
  expect(createThreadButton().disabled).toBe(false);
});

it("opens the client-minted Session ID returned by CreateSession", async () => {
  let publicId = "";
  const sessions = vi.fn<CreateSession>(({ sessionId }) => {
    publicId = sessionId;
    live.snapshot.threads = [threadView({ metadata: { threadId: publicId } })];
    return {
      session: {
        sessionId: publicId,
        placement: {
          kind: {
            case: "environmentHosted",
            value: {
              environment: { name: "startup-test", uid: readySandbox.uid },
              harness: Harness.CODEX,
            },
          },
        },
        status: { materialization: SessionStatus_Materialization.ACCEPTED },
      },
    };
  });
  const onOpenThread = await render({ createSession: sessions });
  await submitNewThread();
  expect(onOpenThread).toHaveBeenCalledWith(publicId);
  expect(createdSession(sessions).sessionId).toBe(publicId);
  expect(sessionStorage.getItem("agentplane:pending-create:startup-test")).toBeNull();
});

it("hides an archived Thread by default, reveals it via Show archived, and unarchives it", async () => {
  live.snapshot.threads = [threadView({ metadata: { threadId: "existing-session", archived: true } })];
  await render();
  expect(container.textContent).not.toContain("existing-session");

  await act(async () => labeledInput("Show archived").click());
  expect(container.textContent).toContain("existing-session");

  const menuButton = [...container.querySelectorAll("button")].find(
    (node) => node.getAttribute("aria-label") === "More actions for existing-session"
  );
  if (!menuButton) throw new Error("Missing per-thread actions menu");
  await act(async () => menuButton.click());
  await act(async () => menuItem("Unarchive").click());

  expect(archiveRequests).toEqual([{ archive: false, sessionId: "existing-session" }]);
});

it("allows archiving an idle Thread while its harness is running", async () => {
  live.snapshot.threads = [
    threadView({
      metadata: { threadId: "existing-session" },
      summary: { attached: { harnessState: HarnessState.RUNNING } },
    }),
  ];
  await render();
  const menuButton = [...container.querySelectorAll("button")].find(
    (node) => node.getAttribute("aria-label") === "More actions for existing-session"
  );
  if (!menuButton) throw new Error("Missing per-thread actions menu");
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
  live.snapshot.threads = [
    threadView({
      metadata: { threadId: "existing-session" },
      summary: { attached: { harnessState: HarnessState.RUNNING, activeTurnId: "history-only-turn" } },
      session,
    }),
  ];
  await render();
  const menuButton = [...container.querySelectorAll("button")].find(
    (node) => node.getAttribute("aria-label") === "More actions for existing-session"
  );
  if (!menuButton) throw new Error("Missing per-thread actions menu");
  await act(async () => menuButton.click());
  expect((menuItem(reason) as HTMLButtonElement).disabled).toBe(true);
});

it("defaults new threads to an offered harness while retaining existing Claude threads", async () => {
  live.snapshot.threads = [threadView({ metadata: { threadId: "old-session", name: "Existing Claude" } })];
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
  await submitNewThread();
  const body = createdSession(sessions);
  expect(body.spec.placement).toEqual({
    environmentHosted: {
      environment: { name: readySandbox.name, uid: readySandbox.uid },
      harness: "HARNESS_CODEX",
    },
  });
});

it("reports a refused suspend from the topbar on the page", async () => {
  await render();
  const suspend = vi.spyOn(sandboxClient, "suspendEnvironment").mockRejectedValue(new Error("Test suspend refused"));
  const button = container.querySelector<HTMLButtonElement>('[aria-label="Suspend"]');
  if (!button) throw new Error("Missing Suspend button");
  await act(async () => button.click());

  await vi.waitFor(() => expect(container.querySelector('[role="alert"]')?.textContent).toBe("Test suspend refused"));
  expect(suspend).toHaveBeenCalledWith(expect.objectContaining({ name: readySandbox.name, uid: readySandbox.uid }));
});

it("keeps lifecycle controls when History Thread summaries are unavailable", async () => {
  live.snapshot.threads = { kind: "unavailable", code: "UNAUTHENTICATED" };
  await render();
  expect(container.querySelector('[aria-label="Suspend"]')).not.toBeNull();
  expect(container.querySelector('[aria-label="More Sandbox actions"]')).not.toBeNull();
  expect(container.textContent).toContain("History Thread summaries are unavailable (UNAUTHENTICATED)");
});

it("keeps the creation form closed until asked, and keeps what was entered when it is closed again", async () => {
  await render();
  expect(newThread().getAttribute("aria-expanded")).toBe("false");
  await act(async () => newThread().click());
  expect(newThread().getAttribute("aria-expanded")).toBe("true");
  await choose("Reasoning effort", "medium");

  await act(async () => newThread().click());
  expect(newThread().getAttribute("aria-expanded")).toBe("false");
  await act(async () => newThread().click());
  expect(labeledInput("Reasoning effort").value).toBe("medium");
});

it("preserves the new Thread draft when switching Sandbox tabs", async () => {
  presetDefaults = { ...DEFAULT_PRESET_DEFAULTS, reasoningEffort: "high" };
  await render();
  await act(async () => newThread().click());
  expect(labeledInput("Reasoning effort").value).toBe("high");
  await choose("Reasoning effort", "medium");

  await act(async () => tab("Status").click());
  expect(tab("Status").getAttribute("aria-selected")).toBe("true");
  await act(async () => tab("Threads").click());
  expect(newThread().getAttribute("aria-expanded")).toBe("true");
  expect(labeledInput("Reasoning effort").value).toBe("medium");
});

it("offers Delete in the actions menu only for a suspended Sandbox", async () => {
  await render();
  const deleteItem = () => {
    const item = [...document.querySelectorAll('[role="menuitem"]')].find((node) =>
      node.textContent?.startsWith("Delete")
    );
    if (!(item instanceof HTMLButtonElement)) throw new Error("Missing Delete menu item");
    return item;
  };
  const menuButton = container.querySelector<HTMLButtonElement>('[aria-label="More Sandbox actions"]');
  if (!menuButton) throw new Error("Missing Sandbox actions menu");
  await act(async () => menuButton.click());
  expect(deleteItem().disabled).toBe(true);
  expect(deleteItem().textContent).toContain("Suspend the sandbox before deleting it");
  await act(async () => menuButton.click());

  readySandbox.observedState!.operatingMode = OperatingMode.SUSPENDED;
  readySandbox.observedState!.phase = EnvironmentPhase.SUSPENDED;
  readySandbox.kubernetesDiagnostics!.pod = undefined;
  await rerender();
  await act(async () => menuButton.click());
  expect(deleteItem().disabled).toBe(false);
  await act(async () => deleteItem().click());
  expect(document.body.textContent).toContain("Delete startup-test?");
  const deleted = vi.spyOn(sandboxClient, "deleteEnvironment").mockResolvedValue(undefined);
  // The confirmation belongs to the incarnation originally selected, even if its name is reused.
  readySandbox.uid = "00000000-0000-4000-8000-000000000099";
  mutableSnapshot.sandbox_uid = readySandbox.uid;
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

it("links the Sandbox and its Threads to their scoped Grafana trace searches", async () => {
  const sandboxMenuButton = await openSandboxActionsMenuForTraceSearch();
  const sandboxLink = menuItem("Sandbox traces Grafana");
  expect(sandboxLink).toBeInstanceOf(HTMLAnchorElement);
  expect(new URL((sandboxLink as HTMLAnchorElement).href).searchParams.get("panes")).toContain("span.sandbox.name");
  const langfuseLink = menuItem("Identity LLM traces Langfuse");
  expect(langfuseLink).toBeInstanceOf(HTMLAnchorElement);
  expect(new URL((langfuseLink as HTMLAnchorElement).href).searchParams.get("filter")).toBe(
    "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.identity;=;test-identity," +
      "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid;=;test-identity-uid"
  );
  await act(async () => sandboxMenuButton.click());

  await openThreadActionsMenu("existing-session");
  const sessionLink = menuItem("Thread traces Grafana");
  expect(sessionLink).toBeInstanceOf(HTMLAnchorElement);
  expect((sessionLink as HTMLAnchorElement).target).toBe("_blank");
  expect(new URL((sessionLink as HTMLAnchorElement).href).searchParams.get("panes")).toContain("span.session.id");
});

it("links the Sandbox's Pod and Node into Headlamp", async () => {
  const sandboxMenuButton = await openSandboxActionsMenuForTraceSearch();
  expect((menuItem("Pod Headlamp") as HTMLAnchorElement).href).toBe(
    "https://headlamp.test.invalid/c/test-cluster/pods/agentplane-test/startup-test"
  );
  expect((menuItem("Node Headlamp") as HTMLAnchorElement).href).toBe(
    "https://headlamp.test.invalid/c/test-cluster/nodes/test-node"
  );
  await act(async () => sandboxMenuButton.click());
});

it("hides Headlamp links when the app leaves Headlamp unconfigured", async () => {
  headlampSettings = null;
  const sandboxMenuButton = await openSandboxActionsMenuForTraceSearch();
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) => node.textContent?.includes("Headlamp"))
  ).toBe(false);
  await act(async () => sandboxMenuButton.click());
});

it("hides Sandbox Langfuse links without the bound Identity UID", async () => {
  readySandbox.identityUid = undefined;
  const sandboxMenuButton = await openSandboxActionsMenuForTraceSearch();
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) =>
      node.textContent?.includes("Identity LLM traces Langfuse")
    )
  ).toBe(false);
  await act(async () => sandboxMenuButton.click());
});

it("hides trace links when the app leaves trace search unconfigured", async () => {
  traceSearchSettings = null;
  const sandboxMenuButton = await openSandboxActionsMenuForTraceSearch();
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) =>
      node.textContent?.includes("Sandbox traces Grafana")
    )
  ).toBe(false);
  await act(async () => sandboxMenuButton.click());

  await openThreadActionsMenu("existing-session");
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) =>
      node.textContent?.includes("Thread traces Grafana")
    )
  ).toBe(false);
});

it("hides Langfuse links independently when Langfuse search is unconfigured", async () => {
  langfuseSearchSettings = null;
  const sandboxMenuButton = await openSandboxActionsMenuForTraceSearch();
  expect(
    [...document.querySelectorAll('[role="menuitem"]')].some((node) =>
      node.textContent?.includes("LLM traces Langfuse")
    )
  ).toBe(false);
  await act(async () => sandboxMenuButton.click());
});

it("keeps Dispatcher activity current while History Thread updates are not being heard", async () => {
  live.snapshot.threads = [
    threadView({
      metadata: { threadId: "quiet", name: "Quiet thread" },
      summary: { feedStatus: FeedStatus.ACTIVE, attached: { harnessState: HarnessState.RUNNING } },
    }),
  ];
  mutableSnapshot.updates_connected = false;
  try {
    await render();
    expect(sessionStatus("Quiet thread")).toBe("Harness attached · ready for input");
  } finally {
    mutableSnapshot.updates_connected = true;
  }
});

it("does not show a previous incarnation's Threads after same-name Sandbox replacement", async () => {
  live.snapshot.thread_snapshot_uid = readySandbox.uid;
  live.snapshot.threads = [threadView({ metadata: { threadId: "old-session", name: "Old Thread" } })];
  await render();
  expect(container.textContent).toContain("Old Thread");
  await act(async () => {
    readySandbox.uid = "00000000-0000-4000-8000-000000000099";
    await rerender();
  });
  expect(container.textContent).not.toContain("Old Thread");
});

it("launches a configured central sampler while preserving the native offerings", async () => {
  centralSamplerEnabled = true;
  presetDefaults = { harness: Harness.CENTRAL_SAMPLER, model: "test-model", setupScript: "echo executor-setup" };
  const sessions = failedCreate("Launch recorded", Code.Unavailable);
  await render({ createSession: sessions });
  expect(labeledInput("Harness").value).toBe("Central sampler");
  expect((container.querySelector('[aria-label="Thread setup script"]') as HTMLTextAreaElement).value).toBe(
    "echo executor-setup"
  );
  await submitNewThread();
  const body = createdSession(sessions);
  expect(body.spec.placement).toEqual({
    centralSamplerV1: {
      executorEnvironment: { name: readySandbox.name, uid: readySandbox.uid },
    },
  });
  expect(body.setupScript?.kind.value).toBe("echo executor-setup");
});
