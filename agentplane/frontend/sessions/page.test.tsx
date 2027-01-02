// @vitest-environment happy-dom
import { IDBDatabase, IDBFactory } from "fake-indexeddb";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import type * as InventoryModule from "./inventory";
import type * as Dispatcher from "./dispatcher_client";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  SessionViewPayloadField,
  SessionViewCommandOutcome,
  SessionViewFeedStatus,
  FeedStatus,
  type SessionViewEntity,
} from "../../history_service/api/history_service_pb";
import { AutosuspendBlockerSchema } from "../../proto/environment_lifecycle_pb";
import { DurationSchema, TimestampSchema, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { changedEnvironment, readyEnvironment, suspendedEnvironment } from "../environments/testing/environment";
import {
  EnvironmentConditionSchema,
  EnvironmentPhase,
  EnvironmentService,
  ReadinessSchema,
  ReadinessState,
  type EnvironmentDescriptor,
} from "../../controlplane/environments/api/environment_service_pb";

import { create, fromJson, type MessageInitShape, type MessageShape } from "@bufbuild/protobuf";
import { AppService } from "../../app/api/app_service_pb";
import { PolicyService } from "../../policy/api/policy_service_pb";
import {
  FrontendConfigSchema,
  TraceSearchSchema,
  type LangfuseSearch,
  type TraceSearch,
} from "../../app/public_config_pb";
import { TEST_REASONING_EFFORTS, testModelCatalog } from "./testing/model_catalog";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type JSX, useState } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanupMounted, mountReact, renderWithMantine } from "../../../util/frontend/testing/react";
import { mountWithTopbar } from "../testing/topbar";
import { createAppQueryClient } from "../transport/query";

import { CommandSchema, Operation, type Command } from "../../proto/command_pb";

import { EventEntrySchema, type EventEntry } from "../../proto/event_log_pb";
import { ItemKind, RecoveryDisposition } from "../../proto/event_pb";
import { HarnessState, LaunchOutcome, SetupState } from "../../proto/session_pb";
import { HarnessAttachment_State } from "../../harness_host/harness_host_pb";
import { IdentitySchema } from "../../proto/identity_pb";
import {
  BatchGetDispatchesResponse_ResultSchema,
  ListSessionDispatchesResponseSchema,
  DeliveryState,
  SessionDispatcherService,
  SessionHandoffSchema,
  SessionHandoff_Phase,
  SessionSchema,
  SessionStatusSchema,
  type Dispatch,
  DispatchSchema,
  type DispatchWorksetSchema,
  SessionStatus_Materialization,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import type * as EnvironmentClientModule from "../environments/client";
import { LANGFUSE_SEARCH_SETTINGS } from "../observability/langfuse_search_fixture";
import { sessionMetadataRoute } from "./testing/session_metadata";
import * as appConfigClient from "../app_config/client";
import {
  submitInput,
  changeModel,
  changeReasoningEffort,
  interruptTurn,
  getDispatch,
  listSessionDispatches,
} from "./dispatcher_client";
import { getSessionListItem } from "./inventory";
import { resumeEnvironment } from "../environments/client";
import { historyRows, rowKey } from "./history/rows";
import { EnvironmentsLiveProvider, useRequiredEnvironmentsLive } from "../environments/live";
import { ReferenceDirectoryProvider } from "../references/directory";
import { SessionsLiveProvider, useRequiredSessionsLive } from "./live";
import { LocalCommands } from "./commands/local_commands";
import { STREAMING_CURSOR } from "../../../util/frontend/markdown";
import { SessionPage } from "./page";
import { timestampLabel } from "./session_presentation";
import { useDispatchWorkset } from "./commands/session_delivery";
import { HistoryRowView } from "./history/row_views";
import { RetainedDisclosureProvider } from "../../../util/frontend/transcript/retained_disclosures";
import { DEGRADED_AFTER_MS, STALE_AFTER_MS, streamRegistry } from "../transport/stream_status";
import { testItem } from "./testing/entity";
import {
  entity,
  environmentDownSession,
  observedHostedSession,
  reference,
  serving,
  SESSION,
  sessionPageState,
  sessionListFixture,
  toggle,
  viewState,
  type SessionListItemInit,
} from "./testing/state";
import { SessionHistorySyncContext, type SessionHistoryState, type SessionHistorySync } from "./history/sync_context";
import { rpcWatchRoute, type ServedRpcWatch } from "../testing/rpc_watch";
import { sessionListWatchRoutes } from "./testing/session_list_watch_routes";

// The Dispatcher's default bounds, which it states in every workset.
const WORKSET_LIMITS = { activeLimit: 1024, recentPerCategoryLimit: 20 };

const COMMAND_TARGET = { environmentUid: "20000000-0000-4000-8000-000000000001" };

function dispatchFixture(fields: MessageInitShape<typeof DispatchSchema>): Dispatch {
  return create(DispatchSchema, { sessionId: SESSION.metadata.sessionId, ...fields });
}

type SessionListItem = InventoryModule.SessionListItem;

vi.mock("./dispatcher_client", async (importOriginal) => ({
  ...(await importOriginal<typeof Dispatcher>()),
  submitInput: vi.fn(),
  changeModel: vi.fn(),
  changeReasoningEffort: vi.fn(),
  interruptTurn: vi.fn(),
  getDispatch: vi.fn(),
  listSessionDispatches: vi.fn(),
}));
vi.mock("./inventory", async (importOriginal) => ({
  ...(await importOriginal<typeof InventoryModule>()),
  getSessionListItem: vi.fn(),
}));
vi.mock("../environments/client", async (importOriginal) => ({
  ...(await importOriginal<typeof EnvironmentClientModule>()),
  resumeEnvironment: vi.fn(),
}));

let favicon: HTMLLinkElement;

// What the environment inventory stream reports -- nothing at all while `environments` is null -- and
// whether it then drops. By default the Session's environment is running on a current inventory, so its
// controls are live.
type Inventory = EnvironmentDescriptor[] | null;

const INVENTORY_IDENTITY_UID = "00000000-0000-4000-8000-000000000003";
// The inventory's name for the composer fixture's Environment.
const ENVIRONMENT_NAME = "composer-test";

function inventoryEnvironment(scenario: "ready" | "suspended" = "ready", wakeOnSend = false): EnvironmentDescriptor {
  const uid = "20000000-0000-4000-8000-000000000001";
  const environment =
    scenario === "ready" ? readyEnvironment(ENVIRONMENT_NAME, uid) : suspendedEnvironment(ENVIRONMENT_NAME, uid);
  environment.identityUid = INVENTORY_IDENTITY_UID;
  if (environment.kubernetesDiagnostics?.pod) environment.kubernetesDiagnostics.pod.uid = "test-pod-1";
  environment.configuration!.wakeOnSend = wakeOnSend;
  return environment;
}

function autosuspendEnvironment(idle_suspend_at: string | null): EnvironmentDescriptor {
  return changedEnvironment(inventoryEnvironment(), {
    configuration: { idleSuspendAfter: create(DurationSchema, { seconds: 900n }) },
    observedState: {
      idleSuspendAt: idle_suspend_at === null ? undefined : timestampFromDate(new Date(idle_suspend_at)),
    },
  });
}
let environments: Inventory = [];
let inventoryFresh = true;
let inventoryDrops = false;
let sharedFeed: FeedStatus = FeedStatus.ACTIVE;
let sharedSession: SessionListItemInit = {};
let inventoryWatches: ServedRpcWatch<typeof EnvironmentService.method.watchEnvironments>[];
let mailboxWatches: ServedRpcWatch<typeof SessionDispatcherService.method.watchMailboxStatus>[];
const TRACE_SEARCH_SETTINGS: TraceSearch = create(TraceSearchSchema, {
  grafanaBaseUrl: "https://grafana.test.invalid",
  tempoDatasourceUid: "tempo-test",
  deploymentEnvironment: "agentplane-test",
});
let traceSearchSettings: TraceSearch | null = TRACE_SEARCH_SETTINGS;
let langfuseSearchSettings: LangfuseSearch | null = LANGFUSE_SEARCH_SETTINGS;
// The Dispatcher watches the page opened, which a test answers itself.
let dispatchWatches: ServedRpcWatch<typeof SessionDispatcherService.method.watchDispatches>[] = [];
let sendWorksetOnOpen: boolean;
let sessionRows: SessionListItem[] | null = null;
let noticeInboxes: Array<{ inboxId: string; sessionId: string; queued: number; unacknowledged: number }> = [];
type AcknowledgeNoticeRequest = MessageShape<typeof AppService.method.acknowledgeCommandNotice.input>;
type AcknowledgeNoticeResponse = MessageInitShape<typeof AppService.method.acknowledgeCommandNotice.output>;
type BatchGetAcknowledgementsRequest = MessageShape<
  typeof AppService.method.batchGetCommandNoticeAcknowledgements.input
>;
type BatchGetAcknowledgementsResponse = MessageInitShape<
  typeof AppService.method.batchGetCommandNoticeAcknowledgements.output
>;
type ListAcknowledgementsRequest = MessageShape<typeof AppService.method.listCommandNoticeAcknowledgements.input>;
type ListAcknowledgementsResponse = MessageInitShape<typeof AppService.method.listCommandNoticeAcknowledgements.output>;
let acknowledgeNotice: (
  request: AcknowledgeNoticeRequest
) => AcknowledgeNoticeResponse | Promise<AcknowledgeNoticeResponse>;
let batchGetAcknowledgements: (
  request: BatchGetAcknowledgementsRequest,
  signal: AbortSignal
) => BatchGetAcknowledgementsResponse | Promise<BatchGetAcknowledgementsResponse>;
let listAcknowledgements: (
  request: ListAcknowledgementsRequest
) => ListAcknowledgementsResponse | Promise<ListAcknowledgementsResponse>;
let selectedReceipts: Array<MessageInitShape<typeof DispatchSchema> & { commandId: string }>;
let receiptBatchRequests: Array<{ commandIds?: string[]; sessionId?: string }>;

function sharedSessionView(): SessionListItem {
  const sharedSummary = sharedSession.summary;
  const attachedOverride =
    sharedSummary && Object.hasOwn(sharedSummary, "attached") ? sharedSummary.attached : SESSION.summary.attached;
  const attached = attachedOverride === undefined ? undefined : { ...SESSION.summary.attached, ...attachedOverride };
  return sessionListFixture({
    metadata: { ...SESSION.metadata, ...sharedSession.metadata },
    summary: {
      ...SESSION.summary,
      ...sharedSummary,
      feedStatus: sharedSummary?.feedStatus ?? sharedFeed,
      attached,
    },
    ...(Object.hasOwn(sharedSession, "session") ? { session: sharedSession.session } : {}),
  });
}

function dispatcherSnapshotSessions(): SessionListItem[] {
  const candidates = sessionRows ?? [SESSION, sharedSessionView()];
  const unique = new Map(candidates.map((sessionItem) => [sessionItem.metadata.sessionId, sessionItem]));
  return [...unique.values()];
}

// A commit can start another transaction (persist, claim, then acknowledge).
// Let React flush effects between batches without advancing delivery timers.
const commits: Promise<void>[] = [];
async function settleOutbox(): Promise<void> {
  do {
    await act(async () => {
      await Promise.all(commits.splice(0));
    });
  } while (commits.length);
}

beforeEach(async () => {
  document.title = "Agentplane";
  favicon = document.createElement("link");
  favicon.id = "agentplane-favicon";
  favicon.rel = "icon";
  favicon.href = "/favicon.svg";
  document.head.append(favicon);
  localStorage.clear();
  vi.stubGlobal("indexedDB", new IDBFactory());
  await restoredStore(SESSION.metadata.sessionId);
  commits.length = 0;
  const start = IDBDatabase.prototype.transaction;
  vi.spyOn(IDBDatabase.prototype, "transaction").mockImplementation(function (
    this: IDBDatabase,
    ...args: Parameters<typeof start>
  ) {
    const tx = start.apply(this, args);
    commits.push(
      new Promise<void>((resolve) => {
        tx.addEventListener("complete", () => resolve());
        tx.addEventListener("abort", () => resolve());
      })
    );
    return tx;
  });
  environments = [inventoryEnvironment()];
  inventoryFresh = true;
  inventoryDrops = false;
  sharedFeed = FeedStatus.ACTIVE;
  sharedSession = {};
  traceSearchSettings = TRACE_SEARCH_SETTINGS;
  langfuseSearchSettings = LANGFUSE_SEARCH_SETTINGS;
  dispatchWatches = [];
  sendWorksetOnOpen = true;
  sessionRows = null;
  noticeInboxes = [];
  acknowledgeNotice = () => create(AppService.method.acknowledgeCommandNotice.output);
  batchGetAcknowledgements = () => create(AppService.method.batchGetCommandNoticeAcknowledgements.output);
  listAcknowledgements = () => create(AppService.method.listCommandNoticeAcknowledgements.output);
  selectedReceipts = [];
  receiptBatchRequests = [];
  vi.spyOn(appConfigClient, "getFrontendConfig").mockImplementation(async () =>
    create(FrontendConfigSchema, {
      traceSearch: traceSearchSettings ?? undefined,
      langfuseSearch: langfuseSearchSettings ?? undefined,
    })
  );
  vi.mocked(getDispatch).mockResolvedValue(null);
  vi.mocked(getSessionListItem).mockImplementation(async () => sharedSessionView());
  vi.spyOn(appConfigClient, "listModels").mockResolvedValue(
    testModelCatalog([{ model: "test-model", displayName: "Test Model", reasoningEfforts: TEST_REASONING_EFFORTS }], [])
  );
  for (const operation of [submitInput, changeModel, changeReasoningEffort, interruptTurn]) {
    vi.mocked(operation).mockReturnValue(new Promise(() => {}));
  }
  const mailboxRoute = rpcWatchRoute(SessionDispatcherService.method.watchMailboxStatus, (watch) => {
    const notice = noticeInboxes.find((item) => item.sessionId === watch.request.sessionId);
    watch.send({
      frame: {
        case: "status",
        value: notice
          ? {
              mailbox: { sessionId: notice.sessionId, mailboxId: notice.inboxId },
              unannouncedCount: BigInt(notice.queued),
              unacknowledgedCount: BigInt(notice.queued + notice.unacknowledged),
            }
          : {},
      },
    });
  });
  const environmentRoute = rpcWatchRoute(EnvironmentService.method.watchEnvironments, (watch) => {
    if (environments === null || inventoryWatches.some((previous) => previous.dropped)) return;
    for (const value of environments) watch.send({ frame: { case: "upsert", value } });
    watch.send({ frame: { case: "caughtUp", value: {} } });
    if (!inventoryFresh || inventoryDrops) watch.drop();
  });
  const sessionWatches = sessionListWatchRoutes(() => sessionRows ?? [sharedSessionView()], {
    sessions: dispatcherSnapshotSessions,
    historical: () => sessionRows ?? [],
  });
  const dispatchRoute = rpcWatchRoute(SessionDispatcherService.method.watchDispatches, (watch) => {
    const worksetSession = watch.request.worksetSessionId;
    if (worksetSession && sendWorksetOnOpen)
      watch.send({
        frame: { case: "workset", value: { sessionId: worksetSession, ...WORKSET_LIMITS } },
        resumeToken: "test-workset",
      });
  });
  dispatchWatches = dispatchRoute.served;
  // The Identity the inventory Environment acts as, which names its Langfuse traces.
  const identityRoute = rpcWatchRoute(PolicyService.method.watchIdentities, (watch) => {
    watch.send({
      frame: { case: "upsert", value: { identity: { name: "composer-test-identity", uid: INVENTORY_IDENTITY_UID } } },
    });
    watch.send({ frame: { case: "caughtUp", value: {} } });
  });
  inventoryWatches = environmentRoute.served;
  mailboxWatches = mailboxRoute.served;

  vi.stubGlobal(
    "fetch",
    rpcFetch([
      sessionMetadataRoute(() => (sessionRows ?? [sharedSessionView()]).map((row) => row.metadata)).route,
      mailboxRoute.route,
      environmentRoute.route,
      ...sessionWatches.routes,
      dispatchRoute.route,
      identityRoute.route,
      rpcRoute(AppService.method.listDraftPresence, () => create(AppService.method.listDraftPresence.output)),
      rpcRoute(AppService.method.listDrafts, () =>
        create(AppService.method.listDrafts.output, { accountKey: "test-operator" })
      ),
      rpcRoute(AppService.method.writeDraft, () => create(AppService.method.writeDraft.output)),
      rpcRoute(AppService.method.acknowledgeCommandNotice, (request) => acknowledgeNotice(request)),
      rpcRoute(AppService.method.batchGetCommandNoticeAcknowledgements, (request, signal) =>
        batchGetAcknowledgements(request, signal)
      ),
      rpcRoute(AppService.method.listCommandNoticeAcknowledgements, (request) => listAcknowledgements(request)),
      rpcWatchRoute(SessionDispatcherService.method.watchSubscriptions, (watch) =>
        watch.send({ frame: { case: "caughtUp", value: {} } })
      ).route,
      rpcRoute(SessionDispatcherService.method.batchGetDispatches, (request) => {
        receiptBatchRequests.push(request);
        const sessionId = request.sessionId || SESSION.metadata.sessionId;
        const results = request.commandIds.map((commandId) => {
          const found = selectedReceipts.find((row) => row.commandId === commandId);
          if (!found)
            return create(BatchGetDispatchesResponse_ResultSchema, {
              commandId,
              result: { case: "notFound", value: {} },
            });
          const receipt = dispatchFixture({ ...found, sessionId });
          return create(BatchGetDispatchesResponse_ResultSchema, {
            commandId,
            result: { case: "dispatch", value: receipt },
          });
        });
        return create(SessionDispatcherService.method.batchGetDispatches.output, { results });
      }),
    ])
  );
});

afterEach(async () => {
  await cleanupMounted();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.resetAllMocks();
  favicon.remove();
  document.title = "Agentplane";
});

it("offers a Grafana trace link from the Session menu when configured", async () => {
  const link = menuItem(await sessionMenuItems(), "Session traces Grafana");
  expect(link).toBeInstanceOf(HTMLAnchorElement);
  expect(new URL((link as HTMLAnchorElement).href).searchParams.get("panes")).toContain("span.session.id");
});

it("offers an Environment-scoped Langfuse link from the active Session menu", async () => {
  const link = menuItem(await sessionMenuItems(), "Identity LLM traces Langfuse");
  expect(link).toBeInstanceOf(HTMLAnchorElement);
  const url = new URL((link as HTMLAnchorElement).href);
  expect(url.searchParams.get("filter")).toBe(
    "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.identity;=;composer-test-identity," +
      "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid;=;00000000-0000-4000-8000-000000000003"
  );
  expect((link as HTMLAnchorElement).target).toBe("_blank");
});

it("keeps the Langfuse link available from a stale Environment snapshot", async () => {
  inventoryFresh = false;
  expect(menuItem(await sessionMenuItems(), "Identity LLM traces Langfuse")).toBeDefined();
});

it("hides the Environment Langfuse link when the snapshot lacks an Identity UID", async () => {
  const environment = inventoryEnvironment();
  environment.identityUid = undefined;
  environments = [environment];
  expect(menuItem(await sessionMenuItems(), "Identity LLM traces Langfuse")).toBeUndefined();
});

it("resolves a UID-only central Environment in More and keeps its Langfuse link scoped to the Session", async () => {
  sharedSession = {
    summary: {
      environment: { uid: COMMAND_TARGET.environmentUid },
      attached: {
        spec: {
          placement: {
            kind: {
              case: "centralSamplerV1",
              value: {
                executorEnvironmentUid: "20000000-0000-4000-8000-000000000001",
              },
            },
          },
        },
      },
    },
  };
  const link = menuItem(await sessionMenuItems(), "Session LLM traces Langfuse");
  expect(document.querySelector('[role="menu"]')?.textContent).toContain("Environment: composer-test");
  expect(link).toBeInstanceOf(HTMLAnchorElement);
  expect(new URL((link as HTMLAnchorElement).href).searchParams.get("filter")).toBe(
    "metadata;stringObject;attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id;=;" +
      SESSION.metadata.sessionId
  );
});

it("hides the Grafana trace link from the Session menu when unconfigured", async () => {
  traceSearchSettings = null;
  expect(menuItem(await sessionMenuItems(), "Session traces Grafana")).toBeUndefined();
});

it("hides only the Langfuse link when Langfuse search is unconfigured", async () => {
  langfuseSearchSettings = null;
  const items = await sessionMenuItems();
  expect(menuItem(items, "Identity LLM traces Langfuse")).toBeUndefined();
  expect(menuItem(items, "Session traces Grafana")).toBeDefined();
});

function TestLiveProviders({ sessionId, children }: { sessionId: string; children: JSX.Element }): JSX.Element {
  const [queryClient] = useState(createAppQueryClient);
  return (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <SessionsLiveProvider openSessionId={sessionId}>
          <EnvironmentsLiveProvider>
            <ReferenceDirectoryProvider>
              <WaitForInventory>{children}</WaitForInventory>
            </ReferenceDirectoryProvider>
          </EnvironmentsLiveProvider>
        </SessionsLiveProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

function WaitForInventory({ children }: { children: JSX.Element }): JSX.Element | null {
  const live = useRequiredEnvironmentsLive();
  return environments === null || live.snapshot !== null ? children : null;
}

function WaitForSessionsSnapshot({ children }: { children: JSX.Element }): JSX.Element | null {
  const live = useRequiredSessionsLive();
  return live.snapshot ? children : null;
}

function page(
  state: SessionHistoryState = sessionPageState(),
  {
    mountKey,
    sessionId = SESSION.metadata.sessionId,
    afterSessionsSnapshot = false,
  }: {
    mountKey?: string;
    sessionId?: string;
    afterSessionsSnapshot?: boolean;
  } = {}
): JSX.Element {
  const sync: SessionHistorySync = {
    HistoryProvider: ({ children }) => <>{children}</>,
    useHistory: () => state,
    useCommandRows: (ids) =>
      state.window?.rows.filter((row) => row.entity.case === "command" && ids.includes(row.entityId)) ?? [],
    usePayload: () => ({ body: null, error: null, retry: () => {} }),
  };
  const content = (
    <SessionHistorySyncContext.Provider value={sync}>
      <SessionPage key={mountKey} sessionId={sessionId} />
    </SessionHistorySyncContext.Provider>
  );
  return (
    <TestLiveProviders sessionId={sessionId}>
      {afterSessionsSnapshot ? <WaitForSessionsSnapshot>{content}</WaitForSessionsSnapshot> : content}
    </TestLiveProviders>
  );
}

async function render(state?: SessionHistoryState): Promise<HTMLDivElement> {
  const { container } = await mountWithTopbar(page(state));
  await settleOutbox();
  return container;
}

async function renderAfterSessionsSnapshot(state?: SessionHistoryState): Promise<HTMLDivElement> {
  const { container } = await mountWithTopbar(page(state, { afterSessionsSnapshot: true }));
  await settleOutbox();
  return container;
}

function composer(container: HTMLDivElement): HTMLTextAreaElement {
  const field = container.querySelector("textarea");
  if (!field) throw new Error("Missing composer");
  return field;
}

async function type(field: HTMLTextAreaElement, text: string): Promise<void> {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")?.set?.call(field, text);
    field.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

async function press(field: HTMLTextAreaElement, init: KeyboardEventInit): Promise<void> {
  await act(async () => {
    field.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, ...init }));
  });
  await settleOutbox();
}

function button(container: HTMLDivElement, label: string): HTMLButtonElement {
  const found = container.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`);
  if (!found) throw new Error(`Missing ${label}`);
  return found;
}

function buttonIn(row: Element | null | undefined, text: string): HTMLButtonElement | undefined {
  return [...(row?.querySelectorAll("button") ?? [])].find((candidate) => candidate.textContent === text);
}

async function sessionMenuItems(): Promise<Element[]> {
  const container = await render();
  await act(async () => button(container, "More").click());
  return [...document.querySelectorAll('[role="menuitem"]')];
}

function menuItem(items: Element[], text: string): Element | undefined {
  return items.find((node) => node.textContent?.includes(text));
}

function sentOperations(): unknown[] {
  const sent = [
    ...vi.mocked(submitInput).mock.calls.map(([, , text], index) => ({
      order: vi.mocked(submitInput).mock.invocationCallOrder[index],
      operation: { case: "submitInput", value: { text } },
    })),
    ...vi.mocked(changeModel).mock.calls.map(([, , model], index) => ({
      order: vi.mocked(changeModel).mock.invocationCallOrder[index],
      operation: { case: "changeModel", value: { model } },
    })),
    ...vi.mocked(changeReasoningEffort).mock.calls.map(([, , effort], index) => ({
      order: vi.mocked(changeReasoningEffort).mock.invocationCallOrder[index],
      operation: { case: "changeReasoningEffort", value: { effort } },
    })),
    ...vi.mocked(interruptTurn).mock.calls.map(([, , turnId], index) => ({
      order: vi.mocked(interruptTurn).mock.invocationCallOrder[index],
      operation: { case: "interruptTurn", value: { turnId } },
    })),
  ];
  return sent.sort((left, right) => left.order - right.order).map((value) => value.operation);
}

it.each<KeyboardEventInit>([{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }])(
  "inserts a newline at the caret on Enter with %o, without sending",
  async (modifier) => {
    const field = composer(await render());
    await type(field, "helloworld");
    field.setSelectionRange(5, 5);
    await press(field, modifier);
    // The caret is put back on the frame after the controlled value lands.
    await act(() => new Promise<void>((resolve) => requestAnimationFrame(() => resolve())));
    expect(field.value).toBe("hello\nworld");
    expect([field.selectionStart, field.selectionEnd]).toEqual([6, 6]);
    expect(submitInput).not.toHaveBeenCalled();
  }
);

it("shows inferred model activity with its provider-measurement explanation", async () => {
  vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-01-01T12:10:00Z"));
  sharedSession = {
    summary: {
      lastModelActivityAt: timestampFromDate(new Date("2026-01-01T12:02:00Z")),
    },
  };
  const container = await render();
  const activity = container.querySelector<HTMLElement>(".agentplane-composer-model-activity");
  expect(activity?.textContent).toContain("Model activity: 8 min ago");
  expect(container.querySelector(".agentplane-session-tail-model-activity")?.textContent).toContain("8 min ago");
  expect(activity?.getAttribute("title")).toContain("not a measured provider request or cache hit");
  expect(container.querySelector(".agentplane-sidebar-row-activity")).toBeNull();
});

it("shows how long the harness has been idle, with the full time on hover", async () => {
  vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-01-01T12:10:00Z"));
  sharedSession = { summary: { idleSince: timestampFromDate(new Date("2026-01-01T12:04:00Z")) } };
  const container = await render();
  const idle = container.querySelector(".agentplane-composer-model-activity time");
  expect(idle?.textContent).toBe("6 min ago");
  expect(idle?.getAttribute("title")).toBe("2026-01-01T12:04:00.000Z");
});

it("collapses model activity and idle timestamps that are close and display the same age", async () => {
  vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-01-01T12:10:00Z"));
  sharedSession = {
    summary: {
      lastModelActivityAt: timestampFromDate(new Date("2026-01-01T11:56:35Z")),
      idleSince: timestampFromDate(new Date("2026-01-01T11:56:55Z")),
    },
  };
  const activity = (await render()).querySelector<HTMLElement>(".agentplane-composer-model-activity");
  expect(activity?.textContent).toBe("Model activity: 13 min ago · Idle");
  expect(activity?.querySelector("time")?.getAttribute("title")).toBe("2026-01-01T11:56:55.000Z");
});

it("keeps distinct model activity and idle ages visible", async () => {
  vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-01-01T12:10:00Z"));
  sharedSession = {
    summary: {
      lastModelActivityAt: timestampFromDate(new Date("2026-01-01T11:57:00Z")),
      idleSince: timestampFromDate(new Date("2026-01-01T11:54:00Z")),
    },
  };
  const activity = (await render()).querySelector<HTMLElement>(".agentplane-composer-model-activity");
  expect(activity?.textContent).toContain("Model activity: 13 min ago · Idle since");
  expect(activity?.querySelector("time")?.getAttribute("title")).toBe("2026-01-01T11:54:00.000Z");
});

it("counts down from the controller deadline on the UI clock without reconnecting inventory", async () => {
  vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
  vi.setSystemTime(Date.parse("2026-01-01T12:00:00Z"));
  environments = [autosuspendEnvironment("2026-01-01T12:12:00Z")];
  const container = await render();
  const hint = container.querySelector(".agentplane-composer-autosuspend");
  expect(hint?.textContent).toBe("Environment autosuspends in ~12m");
  const streams = inventoryWatches.length;

  await act(async () => vi.advanceTimersByTimeAsync(60_000));

  expect(hint?.textContent).toBe("Environment autosuspends in ~11m");
  expect(inventoryWatches).toHaveLength(streams);
  expect(hint?.getAttribute("title")).toContain("Next suspension attempt: 2026-01-01T12:12:00.000Z");
});

it("reports the autosuspend policy while no idle deadline is active", async () => {
  environments = [autosuspendEnvironment(null)];
  const container = await render();
  expect(container.querySelector(".agentplane-composer-autosuspend")?.textContent).toBe("Autosuspend after 15m idle");
});

it("shows an unfamiliar autosuspend blocker without breaking the inventory", async () => {
  environments = [
    changedEnvironment(autosuspendEnvironment(null), {
      observedState: { autosuspendBlockers: [create(AutosuspendBlockerSchema, { reason: "FutureReason" })] },
    }),
  ];
  const container = await render();
  expect(container.querySelector(".agentplane-composer-autosuspend")?.textContent).toBe(
    "Autosuspend waiting: FutureReason"
  );
});

it("explains every runner blocker and links sessions outside the loaded Session listing", async () => {
  const unlistedSession = "00000000-0000-4000-8000-000000000099";
  environments = [
    changedEnvironment(autosuspendEnvironment(null), {
      observedState: {
        autosuspendBlockers: [
          create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: SESSION.metadata.sessionId }),
          create(AutosuspendBlockerSchema, { reason: "PendingCommand", sessionId: unlistedSession }),
          create(AutosuspendBlockerSchema, { reason: "Setup", sessionId: unlistedSession }),
          create(AutosuspendBlockerSchema, { reason: "Activation", sessionId: unlistedSession }),
          create(AutosuspendBlockerSchema, { reason: "Admission", sessionId: undefined }),
        ],
      },
    }),
  ];
  const container = await render();
  const inventories = inventoryWatches.length;
  const mailboxes = mailboxWatches.length;
  const hint = container.querySelector(".agentplane-composer-autosuspend");
  expect(hint?.textContent).toBe("Environment in active use by 00000000 · Details");
  expect(hint?.querySelector("a")?.getAttribute("href")).toBe(`/sessions/${unlistedSession}`);
  await act(async () => hint?.querySelector("button")?.click());
  const details = document.querySelector('[role="dialog"]');
  expect(details?.textContent).toContain("Setup running");
  expect(details?.textContent).toContain("Session starting");
  expect(details?.textContent).toContain("Command being admitted");
  expect(details?.querySelector(`a[href="/sessions/${SESSION.metadata.sessionId}"]`)?.textContent).toBe(
    SESSION.metadata.name
  );
  expect(details?.querySelector(`a[href="/sessions/${unlistedSession}"]`)?.textContent).toBe("00000000");
  expect(inventoryWatches).toHaveLength(inventories);
  expect(mailboxWatches).toHaveLength(mailboxes);
});

it.each([null, "2026-01-01T12:12:00Z"])(
  "links the busy sibling from an idle Session even with a retained deadline (%s)",
  async (deadline) => {
    const sibling = sessionListFixture({
      metadata: { ...SESSION.metadata, sessionId: "00000000-0000-4000-8000-000000000098", name: "Busy sibling" },
      summary: SESSION.summary,
      session: observedHostedSession("00000000-0000-4000-8000-000000000098", { activeTurnId: "sibling-turn" }),
    });
    const active = sessionListFixture({
      metadata: SESSION.metadata,
      summary: { ...SESSION.summary, feedStatus: FeedStatus.ENDED, attached: { harnessState: HarnessState.STOPPED } },
      session: observedHostedSession(SESSION.metadata.sessionId, { activeTurnId: "current-turn" }),
    });
    sessionRows = [active, sibling];
    sharedFeed = FeedStatus.ENDED;
    environments = [
      changedEnvironment(autosuspendEnvironment(deadline), {
        observedState: {
          autosuspendBlockers: [
            create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: SESSION.metadata.sessionId }),
            create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: sibling.metadata.sessionId }),
          ],
        },
      }),
    ];
    const container = await render();
    const hint = container.querySelector(".agentplane-composer-autosuspend");
    expect(hint?.textContent).toBe("Environment in active use by Busy sibling · Details");
    expect(hint?.querySelector("a")?.getAttribute("href")).toBe(`/sessions/${sibling.metadata.sessionId}`);
    expect(hint?.textContent).not.toContain("autosuspends in");
  }
);

it("shows the current session's busy reason instead of a retained deadline", async () => {
  environments = [
    changedEnvironment(autosuspendEnvironment("2026-01-01T12:12:00Z"), {
      observedState: {
        autosuspendBlockers: [
          create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: SESSION.metadata.sessionId }),
        ],
      },
    }),
  ];
  sharedSession = { session: observedHostedSession(SESSION.metadata.sessionId, { activeTurnId: "current-turn" }) };
  const hint = (await render()).querySelector(".agentplane-composer-autosuspend");
  expect(hint?.textContent).toBe("Autosuspend waiting: Turn running");
  expect(hint?.querySelector("a")).toBeNull();
});

it.each([
  ["stale", false, 900, "Autosuspend timing unavailable"],
  ["disabled", true, null, "Autosuspend off"],
] as const)("does not present %s blockers as currently preventing autosuspend", async (_case, fresh, after, text) => {
  inventoryFresh = fresh;
  environments = [
    changedEnvironment(autosuspendEnvironment(null), {
      configuration: {
        idleSuspendAfter: after === null ? undefined : create(DurationSchema, { seconds: BigInt(after) }),
      },
      observedState: {
        autosuspendBlockers: [
          create(AutosuspendBlockerSchema, { reason: "ActiveTurn", sessionId: SESSION.metadata.sessionId }),
        ],
      },
    }),
  ];
  const hint = (await render()).querySelector(".agentplane-composer-autosuspend");
  expect(hint?.textContent).toBe(text);
  expect(hint?.tagName).not.toBe("BUTTON");
});

it("explains executor activity before the Environment becomes ready", async () => {
  environments = [
    changedEnvironment(autosuspendEnvironment(null), {
      observedState: {
        readiness: create(ReadinessSchema, { state: ReadinessState.NOT_READY }),
        autosuspendBlockers: [create(AutosuspendBlockerSchema, { reason: "ExecutorRelay", sessionId: undefined })],
        conditions: [create(EnvironmentConditionSchema, { type: "Ready", status: "False" })],
      },
    }),
  ];
  const hint = (await render()).querySelector(".agentplane-composer-autosuspend");
  expect(hint?.textContent).toBe("Autosuspend waiting: Executor connected");
});

it("reports stale timing as unavailable and does not call a missing loading environment disabled", async () => {
  environments = [autosuspendEnvironment("2026-01-01T12:12:00Z")];
  inventoryFresh = false;
  const stale = await render();
  expect(stale.querySelector(".agentplane-composer-autosuspend")?.textContent).toBe("Autosuspend timing unavailable");

  environments = null;
  const loading = await render();
  expect(loading.querySelector(".agentplane-composer-autosuspend")).toBeNull();
});

it("handles a past deadline without showing a negative countdown", async () => {
  vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-01-01T12:00:00Z"));
  environments = [autosuspendEnvironment("2026-01-01T11:59:00Z")];
  const container = await render();
  expect(container.querySelector(".agentplane-composer-autosuspend")?.textContent).toBe("Autosuspend pending");
});

it.each([
  ["2026-01-01T12:09:30Z", "just now"],
  ["2026-01-01T10:10:00Z", "2 h ago"],
  ["2025-12-29T12:10:00Z", "3 d ago"],
  ["2026-01-01T12:12:00Z", "unknown"],
])("formats model activity at %s as %s", async (at, expected) => {
  vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-01-01T12:10:00Z"));
  sharedSession = { summary: { lastModelActivityAt: timestampFromDate(new Date(at)) } };
  const container = await renderAfterSessionsSnapshot();
  expect(container.querySelector(".agentplane-composer-model-activity")?.textContent).toContain(expected);
});

it("ignores an out-of-range model activity timestamp", () => {
  expect(timestampLabel(create(TimestampSchema, { seconds: 999999999999999999n }))).toBeNull();
});

it("shows unknown at the composer before any model-originated event", async () => {
  const container = await renderAfterSessionsSnapshot();
  expect(container.querySelector(".agentplane-composer-model-activity")?.textContent).toContain("unknown");
});

it("keeps inferred model activity but hides History idle time while Session activity is unknown", async () => {
  vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-01-01T12:10:00Z"));
  sharedSession = {
    summary: {
      lastModelActivityAt: timestampFromDate(new Date("2026-01-01T12:02:00Z")),
      idleSince: timestampFromDate(new Date("2026-01-01T12:04:00Z")),
    },
    session: undefined,
  };
  const container = await render();
  const activity = container.querySelector<HTMLElement>(".agentplane-composer-model-activity");
  expect(activity?.textContent).toContain("Model activity: 8 min ago");
  expect(activity?.textContent).not.toContain("Idle since");
});

it("sends the draft on Enter and clears it", async () => {
  const container = await render();
  const field = composer(container);
  await type(field, "hello");
  await press(field, {});
  expect(sentOperations()).toMatchObject([{ case: "submitInput", value: { text: "hello" } }]);
  expect(field.value).toBe("");
  const bubble = container.querySelector<HTMLElement>('.transcript-user-bubble[data-message-phase="local"]');
  expect(bubble?.querySelector(".transcript-verbatim")?.textContent).toBe("hello");
  expect(bubble?.parentElement?.querySelector('[role="status"] button')?.getAttribute("aria-label")).toBe(
    "Saved in browser · waiting for Dispatcher"
  );
  expect(bubble?.querySelector('[role="status"]')).toBeNull();
  expect(buttonIn(bubble?.parentElement, "Retry")).toBeDefined();
  expect(container.querySelector('[aria-label="Pending commands"]')).toBeNull();
});

function stoppedSession(): SessionHistoryState {
  return sessionPageState({ rows: [viewState({ harness: "stopped", status: SessionViewFeedStatus.ENDED })] });
}

function sessionDuringSetup(): typeof sharedSession {
  return {
    summary: { attached: { setupState: SetupState.SUCCEEDED, harnessState: HarnessState.RUNNING } },
    session: observedHostedSession(SESSION.metadata.sessionId, {
      setup: SetupState.RUNNING,
      harnessState: HarnessAttachment_State.DETACHED,
    }),
  };
}

function renderSuspendedSession({ wakeOnSend }: { wakeOnSend: boolean }): Promise<HTMLDivElement> {
  environments = [
    changedEnvironment(inventoryEnvironment("suspended", wakeOnSend), { observedState: { suspendedBy: "Requested" } }),
  ];
  sharedSession = {
    session: environmentDownSession(SESSION.metadata.sessionId),
    summary: {
      feedStatus: FeedStatus.ENDED,
      attached: {
        harnessState: HarnessState.STOPPED,
        setupState: SetupState.SUCCEEDED,
        launchOutcome: LaunchOutcome.STARTED,
      },
    },
  };
  return render(stoppedSession());
}

it("queues a message through the Dispatcher for a fresh suspended Environment with wake-on-message", async () => {
  const container = await renderSuspendedSession({ wakeOnSend: true });
  const field = composer(container);
  expect(field.disabled).toBe(false);
  expect(button(container, "Send").disabled).toBe(true);
  expect(field.placeholder).toBe(
    "Environment is suspended (on request). Wake on message is on; submitted commands will queue while it wakes. Enter sends, Shift+Enter or Ctrl+Enter for a new line"
  );
  expect(container.querySelector('[role="status"]')).toBeNull();
  expect(buttonIn(container, "Resume Environment")).toBeUndefined();

  await type(field, "Continue after resume");
  await press(field, {});

  expect(field.value).toBe("");
  expect(vi.mocked(submitInput).mock.calls[0]?.[0]).toBe(SESSION.metadata.sessionId);
  expect(sentOperations()).toMatchObject([{ case: "submitInput", value: { text: "Continue after resume" } }]);
});

it("allows drafting and offers resume for a fresh suspended Environment without wake-on-message", async () => {
  vi.mocked(resumeEnvironment).mockResolvedValue(undefined);
  const container = await renderSuspendedSession({ wakeOnSend: false });
  const field = composer(container);
  expect(field.disabled).toBe(false);
  expect(field.placeholder).toBe(
    "Environment is suspended (on request). Wake on message is off; submitted commands stay queued until you resume it manually."
  );
  expect(container.querySelector('[role="status"]')).toBeNull();
  expect(container.querySelector('button[aria-label="Interrupt"]')).toBeNull();
  expect(container.querySelector('button[aria-label="Send"]')).toBeNull();
  const resume = buttonIn(container.querySelector(".agentplane-composer-controls"), "Resume Environment");
  expect(resume).toBeDefined();
  await act(async () => resume?.click());
  expect(resumeEnvironment).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({ name: ENVIRONMENT_NAME, uid: "20000000-0000-4000-8000-000000000001" })
  );
});

async function expectDraftRetained(container: HTMLDivElement): Promise<void> {
  const field = composer(container);
  expect(field.disabled).toBe(false);
  const draft = "Do not send";
  await type(field, draft);
  await press(field, {});
  expect(composer(container).value).toBe(draft);
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toEqual([]);
}

it.each([SetupState.FAILED, SetupState.INTERRUPTED])(
  "does not send input when the observed Session setup is %s",
  async (setupState) => {
    environments = [inventoryEnvironment("ready", true)];
    sharedSession = {
      session: observedHostedSession(SESSION.metadata.sessionId, {
        setup: setupState,
        harnessState: HarnessAttachment_State.DETACHED,
      }),
      summary: {
        feedStatus: FeedStatus.ENDED,
        attached: {
          harnessState: HarnessState.RUNNING,
          setupState: SetupState.SUCCEEDED,
          launchOutcome: LaunchOutcome.STARTED,
        },
      },
    };
    await expectDraftRetained(await render(stoppedSession()));
    expect(submitInput).not.toHaveBeenCalled();
  }
);

it.each<[string, Inventory, boolean]>([
  ["a stale suspended Environment", [inventoryEnvironment("suspended", true)], false],
  ["a missing Environment", [], true],
])("does not submit through %s inventory", async (_name, inventory, fresh) => {
  environments = inventory;
  inventoryFresh = fresh;
  await expectDraftRetained(await render());
  expect(submitInput).not.toHaveBeenCalled();
});

it("blocks sending on an archived Session when its suspended Environment would wake on message", async () => {
  environments = [inventoryEnvironment("suspended", true)];
  sharedSession = { metadata: { archived: true } };
  await expectDraftRetained(await render());
  expect(submitInput).not.toHaveBeenCalled();
});

it("submits once for two Enters before the cleared draft renders, then takes the next draft", async () => {
  environments = [inventoryEnvironment("suspended", true)];
  const field = composer(await render());
  await type(field, "hello");
  await act(async () => {
    const enter = () => field.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    enter();
    enter();
  });
  await settleOutbox();

  expect(sentOperations()).toMatchObject([{ case: "submitInput", value: { text: "hello" } }]);
  await type(field, "second");
  await press(field, {});
  expect(sentOperations()).toMatchObject([
    { case: "submitInput", value: { text: "hello" } },
    { case: "submitInput", value: { text: "second" } },
  ]);
});

it("sends the draft from the Send button, which an empty draft disables", async () => {
  const container = await render();
  expect(button(container, "Send").disabled).toBe(true);
  await type(composer(container), "hello");
  await act(async () => button(container, "Send").click());
  await settleOutbox();

  expect(sentOperations()).toMatchObject([{ case: "submitInput", value: { text: "hello" } }]);
});

it.each([
  [
    "a newly reserved Session",
    {
      summary: {
        feedStatus: FeedStatus.ACTIVE,
        attached: {
          harnessState: HarnessState.RUNNING,
          activeTurnId: "history-only-turn",
          launchOutcome: LaunchOutcome.PENDING,
        },
      },
      session: observedHostedSession(SESSION.metadata.sessionId, { harnessState: HarnessAttachment_State.DETACHED }),
    },
  ],
  [
    "a Session whose harness exited",
    {
      summary: {
        feedStatus: FeedStatus.ENDED,
        attached: {
          harnessState: HarnessState.RUNNING,
          activeTurnId: "history-only-turn",
          launchOutcome: LaunchOutcome.STARTED,
        },
      },
      session: observedHostedSession(SESSION.metadata.sessionId, { harnessState: HarnessAttachment_State.DETACHED }),
    },
  ],
] as const)("sends input to %s without an explicit resume action", async (_name, snapshot) => {
  sharedSession = snapshot;
  const container = await render(stoppedSession());
  expect(composer(container).disabled).toBe(false);
  expect(document.body.textContent).not.toContain("Resume harness");
  expect(container.querySelector(".agentplane-session-status-indicator")?.getAttribute("aria-label")).toBe(
    "Harness not attached"
  );
  await type(composer(container), "Wake for this message");
  await press(composer(container), {});
  expect(sentOperations()).toMatchObject([{ case: "submitInput", value: { text: "Wake for this message" } }]);
  expect(vi.mocked(submitInput).mock.calls[0]?.[0]).toBe(SESSION.metadata.sessionId);
});

it("queues input while one-shot setup runs", async () => {
  sharedSession = sessionDuringSetup();
  const container = await render(stoppedSession());
  expect(composer(container).disabled).toBe(false);
  await type(composer(container), "Continue after setup");
  await press(composer(container), {});
  expect(sentOperations()).toMatchObject([{ case: "submitInput", value: { text: "Continue after setup" } }]);
});

it.each([
  ["a failed Session operation", sessionPageState({ rows: [viewState({ status: SessionViewFeedStatus.FAILED })] })],
  ["failed Session synchronization", sessionPageState({ windowError: "shape unavailable" })],
] as const)("allows drafting but blocks sending during %s", async (_label, state) => {
  await expectDraftRetained(await render(state));
  expect(submitInput).not.toHaveBeenCalled();
});

it("shows a named Session link in the More menu without exposing the raw ID", async () => {
  const container = await render();
  expect(document.body.textContent).not.toContain(SESSION.metadata.sessionId);
  await act(async () => button(container, "More").click());
  const link = document.querySelector(`[role="menu"] a[href$="/sessions/${SESSION.metadata.sessionId}"]`);
  expect(link?.textContent).toBe("Test Session");
  expect(document.body.textContent).not.toContain(SESSION.metadata.sessionId);
});

it("shows a historical Session as read only and hides live Session controls", async () => {
  const historical = sessionListFixture({
    metadata: { sessionId: SESSION.metadata.sessionId, name: "Retained Session" },
    summary: { environment: undefined },
    session: undefined,
    historical: true,
  });
  sessionRows = [historical];
  const container = await render();

  expect(container.textContent).toContain("Historical transcript. Showing retained history in read-only mode");
  expect(container.querySelector<HTMLInputElement>('input[aria-label="Session name"]')?.disabled).toBe(true);
  await act(async () => button(container, "More").click());
  const items = [...document.querySelectorAll('[role="menuitem"]')];
  expect(menuItem(items, "Close Session")).toBeUndefined();
  expect(menuItem(items, "Reopen Session")).toBeUndefined();
  expect(menuItem(items, "Notifications")).toBeUndefined();
  expect(menuItem(items, "Delivery history")).toBeUndefined();

  await type(composer(container), "Do not submit");
  await press(composer(container), {});
  expect(submitInput).not.toHaveBeenCalled();
});

// The topbar drops its Environment label when the name leaves no room, so the menu must carry it.
it("links the Environment and names the harness in the More menu", async () => {
  const container = await render();
  await act(async () => button(container, "More").click());
  const menu = document.querySelector('[role="menu"]');
  expect(menu?.querySelector(`a[href$="/environments/${ENVIRONMENT_NAME}"]`)?.textContent).toBe(ENVIRONMENT_NAME);
  expect(menu?.textContent).toContain("Claude");
});

it("follows the placement, not the Environment History recorded before a handoff", async () => {
  const session = sessionListFixture().session;
  sharedSession = {
    session,
    summary: { environment: { uid: "20000000-0000-4000-8000-000000000002" } },
  };
  environments = [readyEnvironment("previous", "20000000-0000-4000-8000-000000000002")];
  await sessionMenuItems();
  const menu = document.querySelector('[role="menu"]');
  expect(menu?.textContent).toContain(`Environment: ${COMMAND_TARGET.environmentUid.slice(0, 8)}`);
  expect(menu?.textContent).not.toContain("previous");
  expect(document.body.textContent).not.toContain("Autosuspend off");
});

it("reloads a reserved handoff as a pinned same-target retry", async () => {
  const destinationUid = "20000000-0000-4000-8000-000000000002";
  const session = sessionListFixture().session!;
  sharedSession = {
    session: create(SessionSchema, {
      ...session,
      identity: create(IdentitySchema, { uid: INVENTORY_IDENTITY_UID, name: "fixture" }),
      status: create(SessionStatusSchema, {
        materialization: SessionStatus_Materialization.ACCEPTED,
        detached: true,
        acceptsDetachedInput: true,
        hasNativeContinuation: true,
        harnessStoreUid: "00000000-0000-4000-8000-000000000004",
      }),
      handoff: create(SessionHandoffSchema, {
        sourceGeneration: 1n,
        destinationEnvironmentUid: destinationUid,
        phase: SessionHandoff_Phase.RESERVED,
      }),
    }),
  };
  const target = readyEnvironment("pinned-host", destinationUid);
  target.identityUid = INVENTORY_IDENTITY_UID;
  target.configuration!.harnessStoreUid = "00000000-0000-4000-8000-000000000004";
  environments = [target];

  const container = await render();
  expect(container.textContent).toContain("Handoff recovery is pinned to Environment");
  expect(container.textContent).toContain("generation 1");
  expect(container.querySelector('a[href*="/environments/"]')?.textContent).toContain("pinned-host");
  expect(container.querySelector('[aria-label="Destination Environment"]')).toBeNull();
});

it("names a gone Environment by its short UID without linking to a same-name replacement", async () => {
  const replacement = inventoryEnvironment();
  replacement.uid = "20000000-0000-4000-8000-000000000002";
  environments = [replacement];
  const items = await sessionMenuItems();
  const menu = document.querySelector('[role="menu"]');
  expect(menu?.textContent).toContain(`Environment: ${COMMAND_TARGET.environmentUid.slice(0, 8)}`);
  expect(menu?.textContent).not.toContain(ENVIRONMENT_NAME);
  expect(menu?.querySelector('a[href*="/environments/"]')).toBeNull();
  expect(menu?.querySelector(`[title="Environment ${COMMAND_TARGET.environmentUid} no longer exists"]`)).not.toBeNull();
  expect(menuItem(items, "Identity LLM traces Langfuse")).toBeUndefined();
  expect(document.body.textContent).not.toContain("Autosuspend off");
});

it("reads the Environment for the topbar and the composer from the one inventory stream", async () => {
  environments = [
    changedEnvironment(inventoryEnvironment("suspended", true), { observedState: { suspendedBy: "Requested" } }),
  ];
  sharedSession = { session: environmentDownSession(SESSION.metadata.sessionId) };
  const { container, title } = await mountWithTopbar(page());
  const indicator = title.querySelector(".agentplane-session-status-indicator");
  expect(indicator?.getAttribute("data-status")).toBe("suspended");
  expect(composer(container).placeholder).toMatch(/^Environment is suspended \(on request\)\./);
});

it.each<["Idle" | "Requested", string]>([
  ["Idle", "idle"],
  ["Requested", "on request"],
])(
  "says an Environment suspended by %s was suspended %s, in the indicator and composer",
  async (suspendedBy, reason) => {
    environments = [changedEnvironment(inventoryEnvironment("suspended"), { observedState: { suspendedBy } })];
    sharedSession = { session: environmentDownSession(SESSION.metadata.sessionId) };
    const container = await render();
    expect(container.querySelector(".agentplane-session-status-indicator")?.getAttribute("aria-label")).toBe(
      "Environment suspended"
    );
    expect(composer(container).placeholder).toContain(`Environment is suspended (${reason}). Wake on message is off;`);
    expect(container.querySelector('[role="status"]')).toBeNull();
  }
);

it("offers to resume a suspended Environment, and only from a current inventory", async () => {
  vi.mocked(resumeEnvironment).mockResolvedValue(undefined);
  environments = [inventoryEnvironment("suspended")];
  const container = await render();
  const button = buttonIn(container, "Resume Environment");
  await act(async () => button?.click());
  expect(resumeEnvironment).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({ name: ENVIRONMENT_NAME, uid: "20000000-0000-4000-8000-000000000001" })
  );
});

it.each([
  ["a running Environment", [inventoryEnvironment()], true],
  ["a suspended Environment on a stale inventory", [inventoryEnvironment("suspended")], false],
])("does not offer to resume %s", async (_, inventory, fresh) => {
  environments = inventory;
  inventoryFresh = fresh;
  expect(buttonIn(await render(), "Resume Environment")).toBeUndefined();
});

it("holds Resume Environment while its resume is sent, then shows why it was refused", async () => {
  let refuse: (reason: Error) => void = () => undefined;
  vi.mocked(resumeEnvironment).mockImplementation(
    () =>
      new Promise<void>((_, reject) => {
        refuse = reject;
      })
  );
  environments = [inventoryEnvironment("suspended")];
  const container = await render();
  await act(async () => buttonIn(container, "Resume Environment")?.click());

  await vi.waitFor(() => expect(buttonIn(container, "Resume Environment")?.dataset.loading).toBe("true"));
  expect(container.querySelector('[role="alert"]')).toBeNull();

  await act(async () => refuse(new Error("the Environment is being deleted")));
  await vi.waitFor(() =>
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("the Environment is being deleted")
  );
  expect(buttonIn(container, "Resume Environment")?.dataset.loading).toBeUndefined();
});

// A send to a suspended Environment wakes it: it is Running again with no Pod and no Ready condition until
// the controller has started the incarnation.
const waking: EnvironmentDescriptor = changedEnvironment(autosuspendEnvironment(null), {
  observedState: {
    phase: EnvironmentPhase.CREATING,
    readiness: create(ReadinessSchema, { state: ReadinessState.NOT_READY }),
    conditions: [],
  },
  kubernetesDiagnostics: { pod: undefined },
});

it.each([
  ["a current", true, "Environment is starting. Submitted commands will queue until it is ready."],
  [
    "a stale",
    false,
    "Last observed Environment and Pod: Not started. Showing retained Session history; sending and runtime controls are unavailable.",
  ],
])("words a waking Environment on %s inventory without calling it a lasting state", async (_, fresh, notice) => {
  environments = [waking];
  inventoryFresh = fresh;
  const container = await render();
  expect(container.querySelector('[role="status"]')?.textContent).toBe(notice);
  expect(container.querySelector(".agentplane-composer-autosuspend")?.textContent).toBe(
    fresh ? "Autosuspend waiting: Environment starting" : "Autosuspend timing unavailable"
  );
  expect(composer(container).disabled).toBe(false);
});

it.each([null, "2026-01-01T12:12:00Z"])(
  "explains startup while the incarnation waits for runner readiness, with deadline %s",
  async (deadline) => {
    const starting = autosuspendEnvironment(deadline);
    environments = [
      changedEnvironment(starting, {
        observedState: {
          readiness: create(ReadinessSchema, { state: ReadinessState.NOT_READY }),
          conditions: [
            create(EnvironmentConditionSchema, {
              type: "Ready",
              status: "False",
              reason: "AwaitingEnvironmentRuntime",
            }),
          ],
        },
      }),
    ];
    const hint = (await render()).querySelector(".agentplane-composer-autosuspend");
    expect(hint?.textContent).toBe("Autosuspend waiting: Environment starting");
    expect(hint?.getAttribute("title")).not.toContain("Next suspension attempt");
  }
);

it("does not call a failed Pod an Environment that is starting", async () => {
  const running = autosuspendEnvironment(null);
  environments = [
    changedEnvironment(running, {
      observedState: { readiness: create(ReadinessSchema, { state: ReadinessState.NOT_READY }), conditions: [] },
      kubernetesDiagnostics: {
        pod: running.kubernetesDiagnostics?.pod && {
          ...running.kubernetesDiagnostics.pod,
          status: { phase: "Failed" },
        },
      },
    }),
  ];
  const container = await render();
  expect(container.querySelector('[role="status"]')?.textContent).toBe(
    "Last observed Environment and Pod: Failed. Showing retained Session history; sending and runtime controls are unavailable."
  );
  expect(container.querySelector(".agentplane-composer-autosuspend")?.textContent).toBe(
    "Autosuspend timing unavailable"
  );
});

it("shows the Dispatcher's active turn when History reports the runner stopped", async () => {
  sessionRows = [
    sessionListFixture({
      metadata: SESSION.metadata,
      summary: {
        ...SESSION.summary,
        feedStatus: FeedStatus.ENDED,
        attached: { harnessState: HarnessState.STOPPED, activeTurnId: "" },
      },
      session: observedHostedSession(SESSION.metadata.sessionId, { activeTurnId: "turn-1" }),
    }),
  ];
  const indicator = (await render()).querySelector(".agentplane-session-status-indicator");
  expect(indicator?.getAttribute("aria-label")).toBe("Turn running");
  expect(indicator?.getAttribute("data-status")).toBe("running");
});

it("does not infer Dispatcher activity from missing Environment inventory", async () => {
  sharedSession = { metadata: { archived: false } };
  environments = [];
  const indicator = (
    await render(sessionPageState({ rows: [viewState({ status: SessionViewFeedStatus.FAILED })] }))
  ).querySelector(".agentplane-session-status-indicator");
  expect(indicator?.getAttribute("aria-label")).toBe("Harness attached · ready for input");
  expect(indicator?.getAttribute("data-status")).toBe("idle");
});

const RUNNING = inventoryEnvironment();
const SUSPENDED = inventoryEnvironment("suspended");
const ABSENT = "Environment absent from last inventory snapshot. Current availability unknown";

function matching(text: string | RegExp): unknown {
  return typeof text === "string" ? expect.stringContaining(text) : expect.stringMatching(text);
}

it("keeps one environment inventory stream mounted across Session route remounts", async () => {
  const view = await mountWithTopbar(page());
  await view.rerender(page(sessionPageState(), { mountKey: "next-session" }));

  expect(inventoryWatches).toHaveLength(1);
});

it("mounts the Session from the live snapshot without fetching its metadata again", async () => {
  const container = await renderAfterSessionsSnapshot();

  expect(getSessionListItem).not.toHaveBeenCalled();
  expect(container.querySelector("textarea")).not.toBeNull();
});

it("fetches Session metadata when it is absent from the live snapshot", async () => {
  sessionRows = [];

  const container = await renderAfterSessionsSnapshot();

  expect(getSessionListItem).toHaveBeenCalledExactlyOnceWith(SESSION.metadata.sessionId);
  expect(container.querySelector("textarea")).not.toBeNull();
});

it.each([
  ["failed", SessionStatus_Materialization.FAILED],
  ["unknown", SessionStatus_Materialization.UNKNOWN],
])(
  "shows materialization %s without treating missing History as a deleted Environment",
  async (label, materialization) => {
    sharedSession = {
      summary: { environment: undefined, attached: undefined },
      session: {
        sessionId: SESSION.metadata.sessionId,
        placement: {
          kind: {
            case: "centralSamplerV1",
            value: {
              executorEnvironmentUid: COMMAND_TARGET.environmentUid,
            },
          },
        },
        status: {
          materialization,
          reason: "invalid model",
        },
      },
    };
    const container = await renderAfterSessionsSnapshot();
    expect(container.textContent).toContain(`Session materialization ${label} · invalid model`);
    expect(container.textContent).not.toContain("Environment no longer exists");
    expect(container.textContent).toContain("composer-test · Central sampler");
    expect(composer(container).disabled).toBe(false);
    expect(button(container, "Send").disabled).toBe(true);
  }
);

it.each([
  ["failed", SessionStatus_Materialization.FAILED],
  ["unknown", SessionStatus_Materialization.UNKNOWN],
])("keeps retained History visible and allows drafting after materialization %s", async (label, materialization) => {
  sharedSession = {
    summary: { projectionEpoch: "retained-epoch" },
    session: {
      sessionId: SESSION.metadata.sessionId,
      status: {
        materialization,
        reason: "invalid model",
      },
    },
  };
  const container = await renderAfterSessionsSnapshot(
    sessionPageState({ rows: [viewState(), testItem(1, ItemKind.TOOL_CALL, { toolName: "retained-tool" })] })
  );
  expect(container.textContent).toContain(`Session materialization ${label} · invalid model`);
  expect(container.textContent).toContain("retained-tool");
  expect(composer(container).disabled).toBe(false);
});

it("does not infer deletion when no exact Environment identity is known", async () => {
  sharedSession = { summary: { environment: undefined, attached: undefined }, session: undefined };
  const container = await renderAfterSessionsSnapshot();
  expect(container.textContent).toContain("Environment identity unavailable");
  expect(container.textContent).not.toContain("Environment no longer exists");
  expect(composer(container).disabled).toBe(false);
});

it("submits input to an unplaced Sampler Session before the Environment watch catches up", async () => {
  environments = null;
  sharedSession = {
    summary: { environment: undefined, attached: undefined },
    session: { placement: { kind: { case: "centralSamplerV1", value: {} } } },
  };
  const container = await renderAfterSessionsSnapshot();
  const field = composer(container);
  await type(field, "Continue without an Environment");
  expect(button(container, "Send").disabled).toBe(false);
  await press(field, {});

  expect(container.textContent).not.toContain("Environment identity unavailable");
  expect(vi.mocked(submitInput).mock.calls[0]?.[0]).toBe(SESSION.metadata.sessionId);
  expect(sentOperations()).toMatchObject([{ case: "submitInput", value: { text: "Continue without an Environment" } }]);
  await act(async () => button(container, "More").click());
  expect(document.querySelector('[role="menu"]')?.textContent).toContain("Environment: None");
});

it("shows recorded executor Environments by UID in the Session menu dialog", async () => {
  const oldestUid = "21000000-0000-4000-8000-000000000002";
  const suspended = suspendedEnvironment("suspended-executor", "21000000-0000-4000-8000-000000000003");
  environments = [inventoryEnvironment(), suspended];
  sharedSession = {
    summary: {
      environment: undefined,
      attached: undefined,
      executorEnvironmentUids: [COMMAND_TARGET.environmentUid, oldestUid, suspended.uid],
    },
    session: { placement: { kind: { case: "centralSamplerV1", value: {} } } },
  };
  const container = await renderAfterSessionsSnapshot();

  expect(container.textContent).not.toContain("suspended-executor");
  await act(async () => button(container, "More").click());
  const item = menuItem([...document.querySelectorAll('[role="menuitem"]')], "Executor Environments");
  expect(item).toBeDefined();
  await act(async () => (item as HTMLElement).click());
  const dialog = document.querySelector('[role="dialog"]')!;
  const targets = [...dialog.querySelectorAll("li")];
  expect(targets.map((row) => row.textContent)).toEqual([
    "composer-testReady",
    "21000000Not in inventory",
    expect.stringMatching(/^suspended-executorSuspended/),
  ]);
  expect(targets[1]?.querySelector("a")).toBeNull();
});

// The Environment inventory controls whether commands can run or queue; Dispatcher activity owns the
// Session status and stays independent from stale or missing Environment inventory.
it.each<[string, Inventory, { fresh?: boolean; droppedFor?: number }, string | null]>([
  ["a running environment", [RUNNING], {}, null],
  ["an inventory not yet heard from", null, {}, null],
  ["a suspended environment", [SUSPENDED], {}, null],
  ["a deleted environment", [], {}, "Environment no longer exists."],
  ["a running environment on a stale inventory", [RUNNING], { fresh: false }, null],
  ["an absence from a stale inventory", [], { fresh: false }, ABSENT],
  ["a running environment on a stream that just dropped", [RUNNING], { droppedFor: 0 }, null],
  ["an absence from a stream that just dropped", [], { droppedFor: 0 }, ABSENT],
  ["an absence from a stream down past the grace", [], { droppedFor: DEGRADED_AFTER_MS }, ABSENT],
  ["a running environment on a stream down a minute", [RUNNING], { droppedFor: STALE_AFTER_MS }, null],
  [
    "a suspended environment on a stream down a minute",
    [SUSPENDED],
    { droppedFor: STALE_AFTER_MS },
    "and Pod: Suspended.",
  ],
])("explains %s in the header", async (_, inventory, { fresh = true, droppedFor }, status) => {
  vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
  environments = inventory;
  inventoryFresh = fresh;
  inventoryDrops = droppedFor !== undefined;
  const container = await render();
  await act(async () => vi.advanceTimersByTime(droppedFor ?? 0));
  const texts = (role: string) => [...container.querySelectorAll(`[role="${role}"]`)].map((node) => node.textContent);
  expect(texts("status")).toEqual(status === null ? [] : [matching(status)]);
  expect(texts("alert")).toEqual([]);
});

it.each(["running", "dormant", "setup", "suspended", "waking"])(
  "queues an effort change with a %s harness or Environment without optimistically changing it",
  async (state) => {
    if (state === "suspended") environments = [inventoryEnvironment("suspended", true)];
    if (state === "waking") environments = [waking];
    if (state === "setup") sharedSession = sessionDuringSetup();
    const { container, rerender } = await mountWithTopbar(
      page(state === "running" ? sessionPageState() : stoppedSession())
    );
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Model"]')?.disabled).toBe(false);
    const picker = container.querySelector<HTMLInputElement>('input[aria-label="Reasoning effort"]');
    expect(picker?.disabled).toBe(false);
    expect(picker?.value).toBe("low");
    await act(async () => picker?.click());
    const high = [...document.querySelectorAll<HTMLElement>('[role="option"]')].find(
      (option) => option.textContent === "high"
    );
    expect(high).toBeDefined();
    await act(async () => high?.click());
    await settleOutbox();

    expect(sentOperations()).toContainEqual({
      case: "changeReasoningEffort",
      value: expect.objectContaining({ effort: "high" }),
    });
    expect(picker?.value).toBe("low");
    await rerender(page(sessionPageState({ rows: [viewState()] })));
    expect(picker?.value).toBe("low");
  }
);

it.each([
  [{ caughtUp: false }, "Model", true],
  [{ windowError: "test shape gone" }, "Model unavailable", false],
  [{ rows: [viewState({ status: SessionViewFeedStatus.FAILED, model: null })] }, "Model unavailable", false],
  [{ rows: [viewState({ model: null })] }, "Model", false],
])("names why %o shows no model: %s", async (state, placeholder, waiting) => {
  const container = await render(sessionPageState(state));
  const picker = container.querySelector<HTMLInputElement>('input[aria-label="Model"]');
  expect(picker?.placeholder).toBe(placeholder);
  // Until the Session catches up, the field waits on its stream.
  const status = picker?.parentElement?.querySelector('[role="status"]');
  expect(status?.getAttribute("aria-label") ?? null).toBe(waiting ? "Waiting for Session" : null);
});

// A stopped window says so in its own alert; a stream merely reconnecting shows in the indicator only.
it.each<[{ reconnectingFor: number; windowError?: string }, string[]]>([
  [{ reconnectingFor: DEGRADED_AFTER_MS }, []],
  [{ reconnectingFor: STALE_AFTER_MS }, []],
  [{ reconnectingFor: STALE_AFTER_MS, windowError: "test shape gone" }, ["Session synchronization stopped"]],
])("alerts only for a stopped window, never for a Session stream still reconnecting: %o", async (state, alerts) => {
  const container = await render(sessionPageState(state));
  const shown = [...container.querySelectorAll('[role="alert"]')].map((node) => node.textContent);
  expect(shown).toEqual(alerts.map(matching));
});

it("keeps the Session's history under Last seen while its stream reconnects", async () => {
  const container = await render(sessionPageState({ reconnectingFor: DEGRADED_AFTER_MS }));
  const kept = container.querySelector('.agentplane-last-seen[data-stale="true"]');
  expect(kept).not.toBeNull();
  expect(kept!.querySelector('[role="region"][aria-label="Session history"]')).not.toBeNull();
  expect(kept!.textContent).toContain("Last seen");
  expect(container.querySelector('[role="status"][aria-label="Waiting for Session"]')).toBeNull();
});

it.each([
  [{ catchingUpFor: DEGRADED_AFTER_MS }, true],
  [{ catchingUpFor: 0 }, false],
])("keeps saved rows of a window catching up under an undated Last seen past the grace: %o", async (state, stale) => {
  const container = await render(sessionPageState({ ...state, caughtUp: false }));
  const label = container.querySelector('.agentplane-last-seen[data-stale="true"] .agentplane-last-seen-label');
  expect(label?.textContent ?? null).toBe(stale ? "Last seen" : null);
});

it("waits for a window catching up with no rows under its skeleton, with nothing marked last seen", async () => {
  const container = await render(sessionPageState({ rows: [], caughtUp: false, catchingUpFor: DEGRADED_AFTER_MS }));
  expect(container.querySelector('[role="status"][aria-label="Waiting for Session"]')).not.toBeNull();
  expect(container.querySelector(".agentplane-last-seen")).toBeNull();
});

it("keeps a draft typed while the Session catches up and enables its controls once it has", async () => {
  sharedSession = { session: observedHostedSession(SESSION.metadata.sessionId, { activeTurnId: "test-turn" }) };
  const { container, rerender } = await mountWithTopbar(page(sessionPageState({ rows: [], caughtUp: false })));
  const field = composer(container);
  expect(field.disabled).toBe(false);
  await type(field, "Draft while the Session catches up");
  const model = () => container.querySelector<HTMLInputElement>('input[aria-label="Model"]');
  expect(button(container, "Send").disabled).toBe(true);
  expect(button(container, "Interrupt").disabled).toBe(true);
  expect(model()?.disabled).toBe(true);

  await rerender(page(sessionPageState({ rows: [viewState({ activeTurn: "test-turn" })] })));
  expect(composer(container).value).toBe("Draft while the Session catches up");
  expect(button(container, "Send").disabled).toBe(false);
  expect(button(container, "Interrupt").disabled).toBe(false);
  expect(model()?.disabled).toBe(false);
});

it("says which event the fold rejected and holds the Session's controls while keeping the composer", async () => {
  sharedSession = { session: observedHostedSession(SESSION.metadata.sessionId, { activeTurnId: "test-turn" }) };
  const failed = viewState({
    status: SessionViewFeedStatus.FAILED,
    activeTurn: "test-turn",
    feedError: { cursor: 2n, message: "test unmodeled item" },
  });
  const container = await render(sessionPageState({ rows: [failed] }));
  const alerts = [...container.querySelectorAll('[role="alert"]')].map((node) => node.textContent);
  expect(alerts).toEqual([expect.stringContaining("Rejected event 2")]);
  expect(alerts[0]).toContain("Showing verified history through event 1");
  expect(composer(container).disabled).toBe(false);
  expect(button(container, "Interrupt").disabled).toBe(true);
  expect(container.querySelector<HTMLInputElement>('input[aria-label="Model"]')?.disabled).toBe(true);
});

function message(commandId: string, text = "Test input " + commandId): Command {
  return create(CommandSchema, {
    commandId,
    operation: { case: "submitInput", value: { text } },
  });
}

function admission(value: Command): EventEntry {
  return create(EventEntrySchema, {
    cursor: 7n,
    origin: { sourceId: "test-runner", sequence: 7n },
    event: { observation: { case: "commandAdmitted", value: { command: value } } },
  });
}

async function admit(_sessionId: string, commandId: string, text: string): Promise<Dispatch> {
  const command = create(CommandSchema, {
    commandId,
    operation: { case: "submitInput", value: { text } },
  });
  return dispatchFixture({
    commandId,
    ...COMMAND_TARGET,
    state: DeliveryState.RUNNER_ADMITTED,
    admission: admission(command),
  });
}

function sentIds(): string[] {
  return vi.mocked(submitInput).mock.calls.map(([, commandId]) => commandId);
}

function pendingRow(container: Element, commandId: string): HTMLElement {
  const row = container.querySelector<HTMLElement>(`[data-command-id="${commandId}"]`);
  if (!row) throw new Error(`Missing pending command ${commandId}`);
  return row;
}

async function openDeliveryDetails(row: Element): Promise<HTMLElement> {
  const trigger = row.querySelector<HTMLButtonElement>(".agentplane-command-details-trigger");
  if (!trigger) throw new Error("Missing delivery details trigger");
  if (trigger.getAttribute("aria-expanded") !== "true") await act(async () => trigger.click());
  const id = trigger.getAttribute("aria-controls");
  const detail = id && document.getElementById(id);
  if (!detail) throw new Error("Missing delivery details");
  return detail;
}

function progressLabel(container: HTMLDivElement, commandId: string): string | null | undefined {
  const progress = pendingRow(container, commandId).querySelector(".agentplane-command-progress");
  return (
    progress?.querySelector(".agentplane-command-progress-hit")?.getAttribute("aria-label") ?? progress?.textContent
  );
}

function retry(container: HTMLDivElement, commandId: string): HTMLButtonElement {
  const found = [...pendingRow(container, commandId).querySelectorAll("button")].find(
    (candidate) => candidate.textContent === "Retry"
  );
  if (!found) throw new Error(`Missing Retry for ${commandId}`);
  return found;
}

it("does not send a retained command whose admission it already holds", async () => {
  const store = await restoredStore(SESSION.metadata.sessionId);
  const command = message("retained-admitted");
  await store.remember(command);
  await store.acknowledgeDispatch(
    command,
    dispatchFixture({
      commandId: command.commandId,
      state: DeliveryState.RUNNER_ADMITTED,
      admission: admission(command),
    })
  );
  // Its unadmitted sibling being sent shows the mount's delivery ran.
  await store.remember(message("retained-unadmitted"));
  vi.mocked(submitInput).mockImplementation(admit);
  const container = await render();
  expect(sentIds()).toEqual(["retained-unadmitted"]);
  expect(progressLabel(container, "retained-admitted")).toBe("Runner accepted · waiting for agent confirmation");
  expect(
    [...pendingRow(container, "retained-admitted").querySelectorAll(".agentplane-command-light")].map((light) =>
      light.getAttribute("data-state")
    )
  ).toEqual(["done", "done", "done", "waiting"]);
});

it.each([
  ["environment_resuming", "Environment is waking; message is queued"],
  ["environment_wake_failed: unavailable", "Dispatcher could not wake the Environment and keeps retrying: unavailable"],
  ["environment_operator_requested_stop", "An operator stopped the Environment; resume it to send the queued message"],
  ["sandbox_resuming", "Environment is waking; message is queued"],
  ["wake_on_send_disabled", "Message is queued; wake on message is off, so resume the Environment manually to send it"],
  ["sandbox_wake_failed", "Dispatcher could not wake the Environment and keeps retrying"],
  ["sandbox_wake_failed: unavailable", "Dispatcher could not wake the Environment and keeps retrying: unavailable"],
  [
    "runner_unreachable: Unavailable: lost runner reply",
    "Dispatcher could not reach the runner and keeps retrying: Unavailable: lost runner reply",
  ],
])("shows a queued Dispatcher receipt for %s without offering a retry", async (reason, expectedLabel) => {
  const queued = message("queued-by-dispatcher");
  await (await restoredStore(SESSION.metadata.sessionId)).remember(queued);
  vi.mocked(submitInput).mockResolvedValue(
    dispatchFixture({
      commandId: queued.commandId,
      ...COMMAND_TARGET,
      state: DeliveryState.QUEUED_IN_DISPATCHER,
      reason,
      updatedAt: fromJson(TimestampSchema, "2026-10-14T12:00:00Z"),
    })
  );
  const container = await render();
  const row = pendingRow(container, queued.commandId);
  expect(row.querySelector('[data-stage="queued"]')).not.toBeNull();
  expect(progressLabel(container, queued.commandId)).toBe(expectedLabel);
  expect(
    [...row.querySelectorAll(".agentplane-command-light")].map((light) => light.getAttribute("data-state"))
  ).toEqual(["done", "waiting", "future", "future"]);
  expect(buttonIn(row, "Retry")).toBeUndefined();
  expect(buttonIn(row, "Cancel")).toBeUndefined();
});

it("shows the cause when a send-triggered Environment wake misses its deadline", async () => {
  const failed = message("wake-deadline");
  await (await restoredStore(SESSION.metadata.sessionId)).remember(failed);
  const reason = "wake_deadline_expired: Ready=False/Unschedulable: 0/2 nodes are available: PVC is not bound";
  const dispatch = dispatchFixture({
    commandId: failed.commandId,
    ...COMMAND_TARGET,
    state: DeliveryState.FAILED,
    reason,
    updatedAt: fromJson(TimestampSchema, "2026-10-14T12:00:00Z"),
  });
  vi.mocked(submitInput).mockResolvedValue(dispatch);

  const container = await render();
  const row = pendingRow(container, failed.commandId);
  expect(row.querySelector('[data-stage="dispatch_failed"]')).not.toBeNull();
  expect(row.querySelector('[role="alert"]')?.textContent).toBe("Delivery failed");
  expect((await openDeliveryDetails(row)).textContent).toContain(
    "Environment did not become Ready within 10 minutes: Ready=False/Unschedulable: 0/2 nodes are available: PVC is not bound"
  );
  expect(buttonIn(row, "Retry")).toBeUndefined();
  expect(buttonIn(row, "Cancel")).toBeUndefined();
});

it("shows a runner's refusal at runner admission, apart from delivery failures", async () => {
  const refused = message("runner-refused");
  await (await restoredStore(SESSION.metadata.sessionId)).remember(refused);
  const reason = "runner FailedPrecondition: session is blocked";
  vi.mocked(submitInput).mockResolvedValue(
    dispatchFixture({
      commandId: refused.commandId,
      ...COMMAND_TARGET,
      state: DeliveryState.FAILED,
      reason,
      updatedAt: fromJson(TimestampSchema, "2026-10-14T12:00:00Z"),
    })
  );

  const container = await render();
  const row = pendingRow(container, refused.commandId);
  expect(row.querySelector('[data-stage="runner_refused"]')).not.toBeNull();
  expect(row.querySelector('[role="alert"]')?.textContent).toBe("Runner refused");
  expect(
    [...row.querySelectorAll(".agentplane-command-light")].map((light) => light.getAttribute("data-state"))
  ).toEqual(["done", "done", "failed", "future"]);
  expect((await openDeliveryDetails(row)).textContent).toContain(reason);
});

function dispatchReceipt(
  commandId: string,
  state: DeliveryState,
  reason: string | undefined,
  updatedAt: string
): Dispatch {
  return dispatchFixture({
    commandId,
    ...COMMAND_TARGET,
    state,
    reason,
    updatedAt: fromJson(TimestampSchema, updatedAt),
  });
}

async function openedWatch(): Promise<ServedRpcWatch<typeof SessionDispatcherService.method.watchDispatches>> {
  return vi.waitFor(() => {
    const watch = dispatchWatches.find(({ request }) => request.filter?.commandIds.length);
    if (!watch) throw new Error("No command-ID Dispatcher watch");
    return watch;
  });
}

function worksetFrame({
  workset,
  resumeToken,
}: {
  workset: MessageInitShape<typeof DispatchWorksetSchema>;
  resumeToken: string;
}) {
  return create(SessionDispatcherService.method.watchDispatches.output, {
    frame: { case: "workset", value: { ...WORKSET_LIMITS, ...workset } },
    resumeToken,
  });
}

// What the Dispatcher holds, then the frame that says the watch has it all.
async function sendDispatches(rows: Dispatch[]): Promise<void> {
  const watch = await openedWatch();
  await act(async () => {
    for (const [index, dispatch] of rows.entries())
      watch.send({ frame: { case: "dispatch", value: dispatch }, resumeToken: `page-dispatch-${index}` });
    watch.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "page-dispatch-checkpoint" });
  });
  await settleOutbox();
}

function selectedWorksetWatch(
  previous?: ServedRpcWatch<typeof SessionDispatcherService.method.watchDispatches>
): Promise<ServedRpcWatch<typeof SessionDispatcherService.method.watchDispatches>> {
  return vi.waitFor(() => {
    const watch = dispatchWatches.find(
      ({ request, signal }) => request.worksetSessionId === SESSION.metadata.sessionId && !signal.aborted
    );
    if (!watch || watch === previous) throw new Error("No Session workset watch");
    return watch;
  });
}

it("keeps the draft picker open when History arrives", async () => {
  const { container, rerender } = await mountWithTopbar(page({ window: null, error: null }));
  await act(async () => button(container, "Drafts").click());
  expect(button(container, "Drafts").getAttribute("aria-expanded")).toBe("true");
  await rerender(page());
  expect(button(container, "Drafts").getAttribute("aria-expanded")).toBe("true");
});

it("shows Dispatcher delivery before History materializes and keeps one watch when History arrives", async () => {
  const { container, rerender } = await mountWithTopbar(page({ window: null, error: null }));
  const watch = await selectedWorksetWatch();
  await act(async () =>
    watch.send(
      worksetFrame({
        workset: {
          sessionId: SESSION.metadata.sessionId,
          active: [
            {
              commandId: "pre-history",
              operation: Operation.SUBMIT_INPUT,
              state: DeliveryState.QUEUED_IN_DISPATCHER,
            },
          ],
        },
        resumeToken: "pre-history",
      })
    )
  );
  expect(container.querySelector('[role="status"][aria-label="Waiting for Session"]')).not.toBeNull();
  expect(container.textContent).toContain("Queued in Dispatcher · waiting for runner");
  await rerender(page());
  expect(container.textContent).toContain("Queued in Dispatcher · waiting for runner");
  expect(dispatchWatches.filter(({ request }) => request.worksetSessionId !== "")).toEqual([watch]);
});

it("discards the old workset when a Session becomes unavailable and is selected again", async () => {
  function WorksetProbe({ sessionId }: { sessionId: string | null }) {
    const view = useDispatchWorkset(sessionId);
    return <span>{view.snapshot?.recentIssues[0]?.reason ?? "no current workset"}</span>;
  }
  const { container, rerender } = await mountReact(<WorksetProbe sessionId={SESSION.metadata.sessionId} />);
  const first = await selectedWorksetWatch();
  await showIssues(first, issueReceipt("same-session", 1n, "First workset"));
  expect(container.textContent).toBe("First workset");

  await rerender(<WorksetProbe sessionId={null} />);
  expect(first.signal.aborted).toBe(true);
  expect(container.textContent).toBe("no current workset");
  sendWorksetOnOpen = false;
  await rerender(<WorksetProbe sessionId={SESSION.metadata.sessionId} />);
  const next = await selectedWorksetWatch(first);
  expect(next.request.resumeToken).toBe("");
  expect(container.textContent).toBe("no current workset");
  await showIssues(next, issueReceipt("same-session", 2n, "Second workset"));
  expect(container.textContent).toBe("Second workset");
});

it("expires the connection that supplied transfer evidence immediately on clean lease renewal", async () => {
  let connection: AbortSignal | null = null;
  function WorksetProbe() {
    const view = useDispatchWorkset(SESSION.metadata.sessionId);
    connection = view.connection;
    return <span>{view.stale ? "stale" : "current"}</span>;
  }
  const { container } = await mountReact(<WorksetProbe />);
  const first = await selectedWorksetWatch();
  const signal = await vi.waitFor(() => {
    if (!connection) throw new Error("Waiting for the first workset");
    return connection;
  });
  sendWorksetOnOpen = false;
  await act(async () => first.end());
  await vi.waitFor(() => expect(signal.aborted).toBe(true));
  expect(container.textContent).toBe("current");
});

it("releases verified originals from the live Session owner without recovering drafts from the archive", async () => {
  const sessionId = SESSION.metadata.sessionId;
  sendWorksetOnOpen = false;
  const command = message("guarded-transfer");
  const draft = message("never-posted");
  const store = await restoredStore(sessionId);
  await store.remember(command);
  await store.markAttempted(command.commandId);
  await store.remember(draft);
  selectedReceipts = [
    {
      commandId: command.commandId,
      operation: Operation.SUBMIT_INPUT,
      state: DeliveryState.QUEUED_IN_DISPATCHER,
      receiptVersion: 31n,
      environmentUid: "environment-uid",
      command,
    },
  ];
  vi.mocked(listSessionDispatches).mockResolvedValue(create(ListSessionDispatchesResponseSchema));
  const container = await render({ window: null, error: "History offline" });
  await act(async () => buttonIn(container, "Delivery history")!.click());
  const watch = await selectedWorksetWatch();
  expect(receiptBatchRequests).toEqual([]);
  await act(async () => watch.send(worksetFrame({ workset: { sessionId }, resumeToken: "1" })));
  await vi.waitFor(async () =>
    expect((await restoredStore(sessionId)).getSnapshot().commands.map((value) => value.command.commandId)).toEqual([
      draft.commandId,
    ])
  );
  expect(receiptBatchRequests.map(({ commandIds }) => commandIds)).toEqual([[command.commandId]]);
  expect(getDispatch).not.toHaveBeenCalled();
  expect(submitInput).not.toHaveBeenCalled();
});

it("shows server delivery for a fresh browser and defers to settled History", async () => {
  const settled = entity({
    case: "command",
    value: {
      operation: Operation.CHANGE_MODEL,
      outcome: SessionViewCommandOutcome.EFFECTED,
      outcomeCursor: 2n,
      outcomeReason: undefined,
      requestedValue: "test-model",
    },
  });
  settled.entityId = "settled-model";
  settled.cursor = 2n;
  const container = await render(sessionPageState({ rows: [viewState(), settled] }));
  const watch = await selectedWorksetWatch();
  expect(watch.request.filter).toBeUndefined();
  await act(async () => {
    watch.send(
      worksetFrame({
        workset: {
          sessionId: SESSION.metadata.sessionId,
          active: [
            {
              commandId: "remote-message",
              operation: Operation.SUBMIT_INPUT,
              state: DeliveryState.QUEUED_IN_DISPATCHER,
            },
            {
              commandId: "remote-interrupt",
              operation: Operation.INTERRUPT_TURN,
              state: DeliveryState.DELIVERING_TO_RUNNER,
            },
          ],
          recentIssues: [
            {
              commandId: "remote-model",
              operation: Operation.CHANGE_MODEL,
              state: DeliveryState.UNKNOWN,
              journalAdmitted: true,
              reason: "Runner closed before confirming the effect",
            },
            {
              commandId: settled.entityId,
              operation: Operation.CHANGE_MODEL,
              state: DeliveryState.UNKNOWN,
              reason: "Intermediate delivery receipt",
            },
          ],
          recentAdmittedOrCancelled: [
            {
              commandId: "remote-effort",
              operation: Operation.CHANGE_REASONING_EFFORT,
              state: DeliveryState.RUNNER_ADMITTED,
            },
          ],
          moreActiveAvailable: true,
          moreRecentIssuesAvailable: true,
          moreRecentAdmittedOrCancelledAvailable: true,
        },
        resumeToken: "initial-workset",
      })
    );
  });
  expect(container.querySelector('[aria-label="Dispatcher delivery"]')).toBeNull();
  for (const [id, status] of [
    ["remote-message", "queued"],
    ["remote-interrupt", "delivering"],
    ["remote-model", "admitted_unknown"],
  ]) {
    expect(container.querySelectorAll(`[data-command-id="${id}"]`)).toHaveLength(1);
    expect(pendingRow(container, id).querySelector(`[data-stage="${status}"]`)).not.toBeNull();
  }
  expect((await openDeliveryDetails(pendingRow(container, "remote-model"))).textContent).toContain(
    "Runner accepted the command"
  );
  expect(container.querySelector('[data-command-id="remote-effort"]')).toBeNull();
  expect(container.textContent).not.toContain("Intermediate delivery receipt");
  expect(buttonIn(container, "Older delivery issues")).toBeDefined();
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toHaveLength(0);
});

it("keeps one History bubble for an unresolved receipt across dismissal and a newer revision", async () => {
  const input = entity({
    case: "command",
    value: { operation: Operation.SUBMIT_INPUT, outcome: SessionViewCommandOutcome.PENDING },
  });
  input.entityId = "projected-unknown";
  const { container, rerender } = await mountWithTopbar(page({ window: null, error: null }));
  const watch = await selectedWorksetWatch();
  const issue = {
    ...issueReceipt(input.entityId, 32n, "Runner outcome could not be confirmed"),
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.UNKNOWN,
    journalAdmitted: true,
  };
  await showIssues(watch, issue);
  expect((await openDeliveryDetails(pendingRow(container, input.entityId))).textContent).toContain(issue.reason);
  await rerender(page(sessionPageState({ rows: [viewState(), input] })));
  const rows = () => container.querySelectorAll(`[data-command-id="${input.entityId}"]`);
  expect(rows()).toHaveLength(1);
  expect(rows()[0].textContent).toContain("Outcome unknown");
  await act(async () => buttonIn(rows()[0], "Dismiss")!.click());
  expect(rows()).toHaveLength(1);
  expect(rows()[0].textContent).not.toContain(issue.reason);
  await showIssues(watch, { ...issue, receiptVersion: 33n, reason: "A later uncertain outcome" });
  expect(rows()).toHaveLength(1);
  expect((await openDeliveryDetails(rows()[0])).textContent).toContain("A later uncertain outcome");
});

it("shows the Dispatcher input when an unspecified History command has no rendered bubble", async () => {
  const command = entity({
    case: "command",
    value: { operation: Operation.SUBMIT_INPUT, outcome: SessionViewCommandOutcome.UNSPECIFIED },
  });
  command.entityId = "unprojected-input";
  const container = await render(sessionPageState({ rows: [viewState(), command] }));
  const watch = await selectedWorksetWatch();
  await showIssues(watch, {
    ...issueReceipt(command.entityId, 12n),
    operation: Operation.SUBMIT_INPUT,
  });
  expect(container.querySelectorAll(`[data-command-id="${command.entityId}"]`)).toHaveLength(1);
});

it("leaves a locally retained command with its existing browser row", async () => {
  const local = message("local-workset");
  await (await restoredStore(SESSION.metadata.sessionId)).remember(local);
  const container = await render();
  const watch = await selectedWorksetWatch();
  await act(async () => {
    watch.send(
      worksetFrame({
        workset: {
          sessionId: SESSION.metadata.sessionId,
          active: [
            {
              commandId: local.commandId,
              operation: Operation.SUBMIT_INPUT,
              state: DeliveryState.QUEUED_IN_DISPATCHER,
            },
          ],
        },
        resumeToken: "matching",
      })
    );
  });
  expect(pendingRow(container, local.commandId)).not.toBeNull();
  expect(container.querySelectorAll(`[data-command-id="${local.commandId}"]`)).toHaveLength(1);
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toHaveLength(1);
});

const ISSUE_TIMESTAMP = "2026-11-20T12:00:00.123456Z";

function issueReceipt(commandId: string, receiptVersion: bigint, reason = "Delivery refused") {
  return {
    commandId,
    receiptVersion,
    reason,
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.FAILED,
    updatedAt: fromJson(TimestampSchema, ISSUE_TIMESTAMP),
  };
}

async function showIssues(
  watch: ServedRpcWatch<typeof SessionDispatcherService.method.watchDispatches>,
  ...recentIssues: Array<ReturnType<typeof issueReceipt>>
) {
  await act(async () => {
    watch.send(
      worksetFrame({
        workset: { sessionId: SESSION.metadata.sessionId, recentIssues },
        resumeToken: "delivery-issues",
      })
    );
  });
}

it("acknowledges only the exact revision, including a matching local notice, and preserves the local command", async () => {
  const local = message("local-acknowledged");
  const first = issueReceipt(local.commandId, 9007199254740993n);
  const newer = issueReceipt(local.commandId, 9007199254740994n, "Dispatcher found a new problem");
  selectedReceipts = [first];
  const store = await restoredStore(SESSION.metadata.sessionId);
  await store.remember(local);
  await store.updateDispatch(local.commandId, dispatchFixture(first));
  const writes: AcknowledgeNoticeRequest[] = [];
  acknowledgeNotice = (request) => {
    writes.push(request);
    return {};
  };
  const container = await render();
  const watch = await selectedWorksetWatch();
  await showIssues(watch, first);
  const localRow = pendingRow(container, local.commandId);
  expect(localRow).not.toBeNull();
  expect(container.querySelectorAll(`[data-command-id="${local.commandId}"]`)).toHaveLength(1);
  await act(async () => buttonIn(localRow!, "Dismiss")!.click());
  expect(writes).toMatchObject([
    {
      sessionId: SESSION.metadata.sessionId,
      notice: { commandId: local.commandId, receiptVersion: 9007199254740993n },
    },
  ]);
  expect(container.querySelector(`[data-command-id="${local.commandId}"]`)).toBeNull();
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toHaveLength(1);
  await showIssues(watch);
  expect(container.querySelector(`[data-command-id="${local.commandId}"]`)).toBeNull();
  expect(receiptBatchRequests.at(-1)?.commandIds).toEqual([local.commandId]);
  selectedReceipts = [newer];
  await showIssues(watch, newer);
  expect((await openDeliveryDetails(pendingRow(container, local.commandId))).textContent).toContain(
    "Dispatcher found a new problem"
  );
});

it("reconciles a missing receipt by exact ID and original content", async () => {
  const local = message("missing-receipt", ".");
  const unrelated = message("other-missing-receipt", ".");
  for (const command of [local, unrelated]) {
    const store = await restoredStore(SESSION.metadata.sessionId);
    await store.remember(command);
    await store.updateDispatch(
      command.commandId,
      dispatchFixture({
        commandId: command.commandId,
        state: DeliveryState.UNKNOWN,
        reason: "dispatcher_receipt_unavailable",
      })
    );
  }
  const exact = {
    ...issueReceipt(local.commandId, 91n, "Runner could not apply this operation"),
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.UNKNOWN,
  };
  selectedReceipts = [{ ...exact, command: local }];
  const writes: AcknowledgeNoticeRequest[] = [];
  acknowledgeNotice = (request) => {
    writes.push(request);
    return {};
  };
  const container = await render();
  const watch = await selectedWorksetWatch();
  await showIssues(watch, exact);
  expect(container.querySelectorAll(`[data-command-id="${local.commandId}"]`)).toHaveLength(1);
  const bubble = pendingRow(container, local.commandId);
  expect((await openDeliveryDetails(bubble)).textContent).toContain(exact.reason);
  await act(async () => buttonIn(bubble, "Dismiss")!.click());
  expect(writes).toMatchObject([
    { sessionId: SESSION.metadata.sessionId, notice: { commandId: local.commandId, receiptVersion: 91n } },
  ]);
  expect(container.querySelector(`[data-command-id="${local.commandId}"]`)).toBeNull();
  const unmatched = pendingRow(container, unrelated.commandId);
  expect((await openDeliveryDetails(unmatched)).textContent).toContain(
    "Dispatcher did not return a receipt for this command"
  );
  expect(buttonIn(unmatched, "Dismiss")).toBeUndefined();
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toHaveLength(2);
});

it("keeps a saved local failure with no authoritative receipt for acknowledgement", async () => {
  const local = message("unverified-saved-issue");
  const receipt = issueReceipt(local.commandId, 51n, "Saved local failure");
  const store = await restoredStore(SESSION.metadata.sessionId);
  await store.remember(local);
  await store.updateDispatch(local.commandId, dispatchFixture(receipt));
  const request = vi.fn(() => ({
    acknowledgements: [{ notice: { commandId: receipt.commandId, receiptVersion: receipt.receiptVersion } }],
  }));
  batchGetAcknowledgements = request;
  const container = await render();
  const row = pendingRow(container, local.commandId);
  expect((await openDeliveryDetails(row)).textContent).toContain(receipt.reason);
  expect(buttonIn(row, "Dismiss")).toBeUndefined();
  expect(request).not.toHaveBeenCalled();
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toHaveLength(1);
});

it("bounds exact lookup and shared acknowledgement batches when a browser has over 100 saved issues", async () => {
  const store = await restoredStore(SESSION.metadata.sessionId);
  for (let index = 1; index <= 105; index++) {
    const command = message(`saved-issue-${index}`);
    const receipt = issueReceipt(command.commandId, BigInt(index));
    selectedReceipts.push(receipt);
    await store.remember(command);
    await store.updateDispatch(command.commandId, dispatchFixture(receipt));
  }
  const appBatchSizes: number[] = [];
  batchGetAcknowledgements = ({ notices }) => {
    appBatchSizes.push(notices.length);
    return { acknowledgements: notices.map((notice) => ({ notice })) };
  };
  const container = await render();
  const largeBatches = receiptBatchRequests.map((request) => request.commandIds?.length ?? 0);
  expect(largeBatches).toEqual([16, 16, 16, 16, 16, 16, 9]);
  expect(appBatchSizes).toEqual([100, 5]);
  expect(container.querySelector('[data-command-id="saved-issue-105"]')).toBeNull();
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toHaveLength(105);
});

it("dismisses one delivery issue while another's dismissal is saving, and reports a failure at its own issue", async () => {
  let refuse!: () => void;
  const refused = new Promise<never>((_answer, reject) => {
    refuse = () => reject(new ConnectError("test dismissal refused", Code.Unavailable));
  });
  acknowledgeNotice = ({ notice }) =>
    notice?.commandId === "test-held-issue" ? refused : create(AppService.method.acknowledgeCommandNotice.output);
  const container = await render();
  const watch = await selectedWorksetWatch();
  await showIssues(watch, issueReceipt("test-held-issue", 41n), issueReceipt("test-other-issue", 42n));
  const held = pendingRow(container, "test-held-issue");

  await act(async () => buttonIn(held, "Dismiss")!.click());
  await vi.waitFor(() => expect(buttonIn(held, "Dismiss")?.dataset.loading).toBe("true"));
  expect(buttonIn(pendingRow(container, "test-other-issue"), "Dismiss")?.disabled).toBe(false);
  await act(async () => buttonIn(pendingRow(container, "test-other-issue"), "Dismiss")!.click());
  await vi.waitFor(() => expect(container.querySelector('[data-command-id="test-other-issue"]')).toBeNull());
  expect(buttonIn(held, "Dismiss")?.dataset.loading).toBe("true");

  await act(async () => refuse());
  await vi.waitFor(() => expect(held.textContent).toContain("test dismissal refused"));
  expect(held.textContent).toContain("Delivery failed");
});

it("keeps unseen delivery issues visible when acknowledgement reads or writes fail", async () => {
  const unavailable = () => {
    throw new ConnectError("temporarily unavailable", Code.Unavailable);
  };
  batchGetAcknowledgements = unavailable;
  acknowledgeNotice = unavailable;
  const container = await render();
  const watch = await selectedWorksetWatch();
  await showIssues(watch, issueReceipt("keep-unseen", 41n));
  const row = pendingRow(container, "keep-unseen");
  expect(row.textContent).toContain("Delivery failed");
  expect(container.textContent).toContain("Could not load acknowledgements.");
  await act(async () => buttonIn(row, "Dismiss")!.click());
  expect(row.textContent).toContain("Delivery failed");
  expect(container.textContent).toContain("Could not acknowledge the delivery issue.");
});

it.each(["conversation", "archive"])("shares an exact acknowledgement from the %s across both views", async (from) => {
  const issue = issueReceipt("shared-issue", 41n, "Current delivery failure");
  vi.mocked(listSessionDispatches).mockResolvedValue(
    create(ListSessionDispatchesResponseSchema, {
      dispatches: [dispatchFixture(issue)],
    })
  );
  const writes = vi.fn();
  const lookups = vi.fn();
  let finishLookup!: (response: BatchGetAcknowledgementsResponse) => void;
  const olderResponse = new Promise<BatchGetAcknowledgementsResponse>((resolve) => {
    finishLookup = resolve;
  });
  batchGetAcknowledgements = ({ notices }) => {
    lookups(notices);
    return lookups.mock.calls.length === 1 ? olderResponse : { acknowledgements: [] };
  };
  acknowledgeNotice = ({ notice }) => {
    writes(notice);
    return {};
  };

  const container = await render({ window: null, error: null });
  const watch = await selectedWorksetWatch();
  await showIssues(watch, issue);
  const row = pendingRow(container, issue.commandId);
  expect(listSessionDispatches).not.toHaveBeenCalled();
  if (from === "conversation") await act(async () => buttonIn(row, "Dismiss")!.click());
  await act(async () => buttonIn(container, "Delivery history")!.click());
  const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!;
  expect(dialog.textContent).toContain(issue.reason);
  if (from === "archive") await act(async () => buttonIn(dialog, "Dismiss")!.click());
  const exact = { commandId: issue.commandId, receiptVersion: issue.receiptVersion };
  expect(writes.mock.calls).toMatchObject([[exact]]);
  expect(lookups.mock.calls).toMatchObject([[[exact]]]);
  expect(dialog.textContent).toContain("Acknowledged");
  expect(buttonIn(dialog, "Dismiss")).toBeUndefined();
  expect(row.isConnected).toBe(false);

  await act(async () => finishLookup({ acknowledgements: [] }));
  expect(buttonIn(dialog, "Dismiss")).toBeUndefined();
  await showIssues(watch, issueReceipt(issue.commandId, 42n, "A newer delivery failure"));
  const newerRow = pendingRow(container, issue.commandId);
  expect(newerRow.textContent).toContain("Delivery failed");
  expect(buttonIn(newerRow, "Dismiss")).toBeDefined();
  expect(buttonIn(dialog, "Dismiss")).toBeUndefined();
});

it("keeps older issues actionable after every recent issue is acknowledged", async () => {
  const recent = Array.from({ length: 20 }, (_, index) =>
    issueReceipt(`recent-${index}`, BigInt(200 + index), "Already acknowledged")
  );
  const prior = issueReceipt("older-receipt", 9007199254740993n, "Older failure still needs attention");
  const retainedRow = dispatchFixture(prior);
  vi.mocked(listSessionDispatches).mockImplementation(async (_, options) =>
    create(ListSessionDispatchesResponseSchema, {
      dispatches: options?.pageToken ? [retainedRow] : [],
      nextPageToken: options?.pageToken ? "" : "oldest",
    })
  );
  const writes: AcknowledgeNoticeRequest[] = [];
  const acknowledged = new Map(recent.map(({ commandId, receiptVersion }) => [commandId, receiptVersion]));
  batchGetAcknowledgements = ({ notices }) => ({
    acknowledgements: notices
      .filter(({ commandId, receiptVersion }) => acknowledged.get(commandId) === receiptVersion)
      .map((notice) => ({ notice })),
  });
  acknowledgeNotice = (request) => {
    const { notice } = request;
    if (notice?.receiptVersion === undefined) throw new Error("Expected a receipt revision");
    writes.push(request);
    acknowledged.set(notice.commandId, notice.receiptVersion);
    return {};
  };
  const container = await render();
  const watch = await selectedWorksetWatch();
  await act(async () => {
    watch.send(
      worksetFrame({
        workset: { sessionId: SESSION.metadata.sessionId, recentIssues: recent, moreRecentIssuesAvailable: true },
        resumeToken: "clipped-workset",
      })
    );
  });
  expect(container.textContent).not.toContain("Already acknowledged");
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toHaveLength(0);
  await act(async () => buttonIn(container, "Older delivery issues")!.click());
  const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!;
  await act(async () => buttonIn(dialog, "Older")!.click());
  expect(dialog.textContent).toContain(prior.reason);
  await act(async () => buttonIn(dialog, "Dismiss")!.click());
  expect(writes).toMatchObject([
    {
      sessionId: SESSION.metadata.sessionId,
      notice: { commandId: prior.commandId, receiptVersion: prior.receiptVersion },
    },
  ]);
  expect(buttonIn(dialog, "Dismiss")).toBeUndefined();
  expect(dialog.textContent).toContain(prior.reason);
  expect(buttonIn(container, "Older delivery issues")).toBeDefined();
});

it("refreshes saved receipts and dismissals on return to the tab and ignores the superseded lookup", async () => {
  const local = message("saved-while-away");
  const issue = issueReceipt(local.commandId, 9007199254740993n);
  const store = await restoredStore(SESSION.metadata.sessionId);
  await store.remember(local);
  await store.updateDispatch(local.commandId, dispatchFixture(issue));
  selectedReceipts = [issue];
  const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  let failFirst!: (error: ConnectError) => void;
  let firstSignal: AbortSignal | undefined;
  batchGetAcknowledgements = ({ notices }, signal) => {
    if (!firstSignal) {
      firstSignal = signal;
      return new Promise<never>((_, reject) => {
        failFirst = reject;
      });
    }
    return { acknowledgements: [{ notice: notices[0] }] };
  };

  const container = await render();
  const row = pendingRow(container, local.commandId);
  const changeVisibility = async (state: DocumentVisibilityState) => {
    visibility.mockReturnValue(state);
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
  };
  await changeVisibility("hidden");
  expect(firstSignal?.aborted).toBe(false);
  expect(receiptBatchRequests).toHaveLength(1);
  await changeVisibility("visible");
  expect(firstSignal?.aborted).toBe(true);
  expect(receiptBatchRequests).toHaveLength(2);
  expect(row.isConnected).toBe(false);
  await act(async () => failFirst(new ConnectError("late failure", Code.Unavailable)));
  expect(container.textContent).not.toContain("Could not load acknowledgements.");
  expect(container.querySelector('[data-command-id="saved-while-away"]')).toBeNull();
});

it("keeps a newer receipt visible when its acknowledgement lookup fails", async () => {
  const earlier = issueReceipt("fresh-revision", 40n, "Earlier failure");
  const newer = issueReceipt(earlier.commandId, 41n, "A new delivery problem");
  batchGetAcknowledgements = ({ notices }) => {
    if (notices[0].receiptVersion === newer.receiptVersion)
      throw new ConnectError("temporarily unavailable", Code.Unavailable);
    return { acknowledgements: [{ notice: notices[0] }] };
  };
  const container = await render();
  const watch = await selectedWorksetWatch();
  await showIssues(watch, earlier);
  expect(container.textContent).not.toContain(earlier.reason);
  await showIssues(watch, newer);
  expect((await openDeliveryDetails(pendingRow(container, newer.commandId))).textContent).toContain(newer.reason);
  expect(container.textContent).toContain("Could not load acknowledgements.");
});

it("ignores an obsolete acknowledgement batch after the same Dispatcher issue advances", async () => {
  const old = issueReceipt("new-revision", 123n);
  let finishOld: ((value: BatchGetAcknowledgementsResponse) => void) | undefined;
  const batchSizes: number[] = [];
  batchGetAcknowledgements = ({ notices }) => {
    batchSizes.push(notices.length);
    if (notices.some((notice) => notice.receiptVersion === 123n)) {
      return new Promise<BatchGetAcknowledgementsResponse>((resolve) => {
        finishOld = resolve;
      });
    }
    return { acknowledgements: [] };
  };
  const container = await render();
  const watch = await selectedWorksetWatch();
  await showIssues(watch, old);
  await showIssues(watch, issueReceipt(old.commandId, 124n, "Current issue"));
  await act(async () =>
    finishOld?.({ acknowledgements: [{ notice: { commandId: old.commandId, receiptVersion: 123n } }] })
  );
  expect((await openDeliveryDetails(pendingRow(container, old.commandId))).textContent).toContain("Current issue");
  expect(batchSizes).toEqual([1, 1]);
});

it("revisits paginated acknowledgements on a fresh browser while History is unavailable", async () => {
  const issue = issueReceipt("persisted-issue", 51n);
  const acknowledgedIssue = {
    notice: { commandId: issue.commandId, receiptVersion: issue.receiptVersion },
    acknowledgedAt: fromJson(TimestampSchema, ISSUE_TIMESTAMP),
  };
  const seenPages: string[] = [];
  vi.mocked(listSessionDispatches).mockResolvedValue(create(ListSessionDispatchesResponseSchema));
  batchGetAcknowledgements = () => ({ acknowledgements: [acknowledgedIssue] });
  listAcknowledgements = (request) => {
    expect(request.pageSize).toBe(25);
    const token = request.pageToken ?? "";
    seenPages.push(token);
    const page = token ? Number(token) : 1;
    const acknowledgements = Array.from({ length: 25 }, (_, index) =>
      page === 1 && index === 0
        ? acknowledgedIssue
        : {
            notice: { commandId: `page-${page}-notice-${index}`, receiptVersion: BigInt(page * 100 + index + 1) },
            acknowledgedAt: fromJson(TimestampSchema, ISSUE_TIMESTAMP),
          }
    );
    return { acknowledgements, nextPageToken: page < 5 ? String(page + 1) : undefined };
  };
  const container = await render({ window: null, error: null });
  const watch = await selectedWorksetWatch();
  await showIssues(watch, issue);
  expect(container.textContent).not.toContain("Delivery refused");
  await act(async () => buttonIn(container, "Delivery history")!.click());
  const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!;
  const tab = [...dialog.querySelectorAll<HTMLButtonElement>('[role="tab"]')].find(
    (element) => element.textContent === "Acknowledged"
  );
  await act(async () => tab!.click());
  expect(dialog.textContent).toContain("persisted-issue");
  expect(dialog.textContent).toContain("Delivery refused");
  await showIssues(watch);
  selectedReceipts = [issue];
  await act(async () => buttonIn(dialog, "Inspect original receipt")!.click());
  expect(dialog.textContent).toContain("Delivery refused");
  for (let page = 1; page <= 5; page++) {
    expect(dialog.textContent).toContain(`page-${page}-notice-24`);
    if (page < 5) await act(async () => buttonIn(dialog, "Older")!.click());
  }
  expect(seenPages).toEqual(["", "2", "3", "4", "5"]);
});

it("reads a full current reason by command ID and retains the view while the workset reconnects", async () => {
  const container = await render();
  const watch = await selectedWorksetWatch();
  const updatedAt = fromJson(TimestampSchema, "2026-11-20T12:00:00Z");
  const reason = "Runner effect could not be confirmed while the Environment was unavailable.";
  const row = {
    commandId: "truncated-reason-dispatch",
    operation: Operation.SUBMIT_INPUT,
    state: DeliveryState.UNKNOWN,
    updatedAt,
    receiptVersion: 71n,
  };
  selectedReceipts = [{ ...row, reason }];
  await act(async () => {
    watch.send(
      worksetFrame({
        workset: {
          sessionId: SESSION.metadata.sessionId,
          recentIssues: [{ ...row, reason: "Runner effect could not be confirmed", reasonTruncated: true }],
        },
        resumeToken: "saved-workset",
      })
    );
  });
  const panel = await openDeliveryDetails(pendingRow(container, row.commandId));
  await act(async () => buttonIn(panel, "Show full reason")?.click());
  expect(receiptBatchRequests.at(-1)?.commandIds).toEqual([row.commandId]);
  expect(panel.textContent).toContain(reason);
  const kept = () => pendingRow(container, row.commandId).closest('.agentplane-last-seen[data-stale="true"]');
  expect(kept()).toBeNull();
  const clock = streamRegistry.now;
  streamRegistry.now = () => Date.now() + DEGRADED_AFTER_MS;
  try {
    await act(async () => watch.refuse(Code.Unavailable, "test dispatcher unavailable"));
    await vi.waitFor(() => expect(kept()?.textContent).toMatch(/^Last seen \d+ s ago/));
    expect(panel.textContent).toContain(reason);
    await act(async () => window.dispatchEvent(new Event("online")));
    await settleOutbox();

    const replacement = await selectedWorksetWatch(watch);
    expect(replacement.request.resumeToken).toBe("saved-workset");
    await act(async () =>
      replacement.send(worksetFrame({ workset: { sessionId: SESSION.metadata.sessionId }, resumeToken: "fresh" }))
    );
    expect(container.textContent).not.toContain(reason);
    expect(container.querySelector('.agentplane-last-seen[data-stale="true"]')).toBeNull();
  } finally {
    streamRegistry.now = clock;
  }
});

it("replaces a queued Dispatcher receipt with the failure its stream reports", async () => {
  const waiting = message("queued-then-failed");
  await (await restoredStore(SESSION.metadata.sessionId)).remember(waiting);
  const queued = dispatchReceipt(
    waiting.commandId,
    DeliveryState.QUEUED_IN_DISPATCHER,
    "environment_not_ready",
    "2026-10-17T12:26:30Z"
  );
  vi.mocked(submitInput).mockResolvedValue(queued);

  const container = await render();
  expect(progressLabel(container, waiting.commandId)).toBe("Environment is not ready; message is queued");
  await sendDispatches([
    dispatchReceipt(
      waiting.commandId,
      DeliveryState.FAILED,
      "runner NotFound: no rollout found for Session id",
      "2026-10-17T12:26:35Z"
    ),
  ]);

  await vi.waitFor(() =>
    expect(pendingRow(container, waiting.commandId).querySelector('[data-stage="runner_refused"]')).not.toBeNull()
  );
});

it("follows the dispatches of queued commands only until they settle", async () => {
  const waiting = message("followed-until-admitted");
  await (await restoredStore(SESSION.metadata.sessionId)).remember(waiting);
  const queued = dispatchReceipt(
    waiting.commandId,
    DeliveryState.QUEUED_IN_DISPATCHER,
    "environment_not_ready",
    "2026-10-17T12:26:30Z"
  );
  vi.mocked(submitInput).mockResolvedValue(queued);

  await render();
  const watch = await openedWatch();
  expect(watch.request.filter?.commandIds).toEqual([waiting.commandId]);
  await sendDispatches([
    dispatchReceipt(waiting.commandId, DeliveryState.RUNNER_ADMITTED, undefined, "2026-10-17T12:26:45Z"),
  ]);

  await vi.waitFor(() => expect(watch.signal.aborted).toBe(true));
});

it("keeps queued commands under Last seen while their Dispatcher watch is out, until it catches up again", async () => {
  const waiting = message("queued-through-outage");
  await (await restoredStore(SESSION.metadata.sessionId)).remember(waiting);
  const queued = (at: string) =>
    dispatchReceipt(waiting.commandId, DeliveryState.QUEUED_IN_DISPATCHER, "environment_not_ready", at);
  vi.mocked(submitInput).mockResolvedValue(queued("2026-10-17T12:26:30Z"));
  const container = await render();
  await sendDispatches([queued("2026-10-17T12:26:31Z")]);
  const kept = () => pendingRow(container, waiting.commandId).closest('.agentplane-last-seen[data-stale="true"]');
  expect(kept()).toBeNull();

  const clock = streamRegistry.now;
  streamRegistry.now = () => Date.now() + DEGRADED_AFTER_MS;
  try {
    const first = await openedWatch();
    await act(async () => first.refuse(Code.Unavailable, "test dispatcher unavailable"));
    await vi.waitFor(() => expect(kept()?.textContent).toMatch(/^Last seen \d+ s ago/));
    expect(container.textContent).not.toContain("Command delivery updates disconnected");

    const next = await vi.waitFor(
      () => {
        const watch = dispatchWatches.find((w) => w !== first && w.request.filter?.commandIds.length);
        if (!watch) throw new Error("No second command-ID Dispatcher watch");
        return watch;
      },
      { timeout: 3_000 }
    );
    await act(async () => next.send({ frame: { case: "caughtUp", value: {} }, resumeToken: "after-outage" }));
    await vi.waitFor(() => expect(kept()).toBeNull());
  } finally {
    streamRegistry.now = clock;
  }
});

it("keeps a missing Dispatcher receipt unconfirmed", async () => {
  const waiting = message("missing-dispatch-receipt");
  await (await restoredStore(SESSION.metadata.sessionId)).remember(waiting);
  vi.mocked(submitInput).mockResolvedValue(
    dispatchReceipt(
      waiting.commandId,
      DeliveryState.QUEUED_IN_DISPATCHER,
      "environment_not_ready",
      "2026-10-17T12:26:30Z"
    )
  );

  const container = await render();
  await sendDispatches([]);

  const row = pendingRow(container, waiting.commandId);
  await vi.waitFor(() =>
    expect(row.querySelector('[role="status"]')?.textContent).toBe("Dispatcher receipt unconfirmed")
  );
  expect(row.querySelector(".agentplane-command-light")?.getAttribute("data-state")).toBe("uncertain");
  expect((await openDeliveryDetails(row)).textContent).toContain(
    "Dispatcher did not return a receipt for this command"
  );
  expect(row.querySelector('[role="alert"]')).toBeNull();
});

it("opens compact command detail on touch and closes on blur or Escape", async () => {
  await (await restoredStore(SESSION.metadata.sessionId)).remember(message("touch"));
  const container = await render();
  const progress = pendingRow(container, "touch").querySelector<HTMLElement>(".agentplane-command-progress");
  const indicator = progress?.querySelector<HTMLButtonElement>(".agentplane-command-progress-hit");
  expect(indicator?.getAttribute("aria-label")).toBeTruthy();
  expect(progress?.querySelectorAll(".agentplane-command-light")).toHaveLength(4);
  expect(progress?.hasAttribute("data-touch-open")).toBe(false);
  const tap = () => {
    const event = new Event("pointerdown", { bubbles: true });
    Object.defineProperty(event, "pointerType", { value: "touch" });
    indicator?.dispatchEvent(event);
  };
  await act(async () => tap());
  expect(progress?.getAttribute("data-touch-open")).toBe("true");
  await act(async () => tap());
  expect(progress?.hasAttribute("data-touch-open")).toBe(false);
  await act(async () => tap());
  await act(async () => {
    indicator?.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
  });
  expect(progress?.hasAttribute("data-touch-open")).toBe(false);
  await act(async () => {
    indicator?.focus();
    tap();
  });
  expect(progress?.getAttribute("data-touch-open")).toBe("true");
  await act(async () => indicator?.blur());
  expect(progress?.hasAttribute("data-touch-open")).toBe(false);
});

it("lets the browser cancel only a locally queued, never-sent message", async () => {
  const online = vi.spyOn(navigator, "onLine", "get").mockReturnValue(false);
  await (await restoredStore(SESSION.metadata.sessionId)).remember(message("unsent"));
  const container = await render();
  expect(vi.mocked(submitInput)).not.toHaveBeenCalled();
  const row = pendingRow(container, "unsent");
  expect(buttonIn(row, "Cancel")).toBeDefined();
  expect(buttonIn(row, "Retry")).toBeUndefined();
  await act(async () => buttonIn(row, "Cancel")?.click());
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toEqual([]);
  online.mockReturnValue(true);
  await act(async () => window.dispatchEvent(new Event("online")));
  await settleOutbox();

  expect(vi.mocked(submitInput)).not.toHaveBeenCalled();
});

it("does not offer Cancel once an offline command has begun its first HTTP attempt", async () => {
  const online = vi.spyOn(navigator, "onLine", "get").mockReturnValue(false);
  await (await restoredStore(SESSION.metadata.sessionId)).remember(message("queued"));
  const container = await render();
  expect(buttonIn(pendingRow(container, "queued"), "Cancel")).toBeDefined();
  online.mockReturnValue(true);
  await act(async () => window.dispatchEvent(new Event("online")));
  await settleOutbox();

  expect(sentIds()).toEqual(["queued"]);
  expect(await (await restoredStore(SESSION.metadata.sessionId)).cancelUnsent("queued")).toBe(false);
  expect(buttonIn(pendingRow(container, "queued"), "Cancel")).toBeUndefined();
});

it("checks an ambiguous submission against the stored command without resending it", async () => {
  await (await restoredStore(SESSION.metadata.sessionId)).remember(message("hung"));
  let expire!: (reason: unknown) => void;
  vi.mocked(submitInput).mockReturnValueOnce(
    new Promise((_resolve, reject) => {
      expire = reject;
    })
  );
  vi.mocked(getDispatch).mockResolvedValue(
    dispatchFixture({
      commandId: "hung",
      ...COMMAND_TARGET,
      command: message("hung"),
      state: DeliveryState.RUNNER_ADMITTED,
    })
  );
  const container = await render();
  expect(progressLabel(container, "hung")).toContain("Saved in browser · waiting for Dispatcher");
  expect(
    [...pendingRow(container, "hung").querySelectorAll(".agentplane-command-light")].map((light) =>
      light.getAttribute("data-state")
    )
  ).toEqual(["waiting", "future", "future", "future"]);
  expect(pendingRow(container, "hung").querySelectorAll("[data-state=waiting]")).toHaveLength(1);

  await act(async () => expire(new DOMException("signal timed out", "TimeoutError")));
  expect(progressLabel(container, "hung")).toContain("Dispatcher receipt unconfirmed");
  expect(pendingRow(container, "hung").querySelector('[data-state="uncertain"]')).not.toBeNull();
  expect((await openDeliveryDetails(pendingRow(container, "hung"))).textContent).toContain("signal timed out");
  expect(sentIds()).toEqual(["hung"]);

  await act(async () => retry(container, "hung").click());
  await settleOutbox();

  expect(sentIds()).toEqual(["hung"]);
  expect(getDispatch).toHaveBeenCalledWith(SESSION.metadata.sessionId, "hung", expect.any(AbortSignal));
  expect(progressLabel(container, "hung")).toContain("Runner accepted · waiting for agent confirmation");
  expect(progressLabel(container, "hung")).not.toContain("signal timed out");
});

it("leaves a command whose delivery reply was lost unconfirmed", async () => {
  await (await restoredStore(SESSION.metadata.sessionId)).remember(message("lost"));
  vi.mocked(submitInput).mockRejectedValueOnce(new Error("Command admission unconfirmed: 503"));
  const container = await render();
  expect(progressLabel(container, "lost")).toBe("Dispatcher receipt unconfirmed");
  expect((await openDeliveryDetails(pendingRow(container, "lost"))).textContent).toContain(
    "Command admission unconfirmed: 503"
  );
});

it("resends the stored command on Retry once the Dispatcher reports no receipt for it", async () => {
  await (await restoredStore(SESSION.metadata.sessionId)).remember(message("resent"));
  vi.mocked(submitInput).mockRejectedValueOnce(new Error("Command admission unconfirmed: 504"));
  vi.mocked(submitInput).mockImplementationOnce(admit);
  const container = await render();
  expect(progressLabel(container, "resent")).toBe("Dispatcher receipt unconfirmed");

  await act(async () => retry(container, "resent").click());
  await settleOutbox();

  expect(getDispatch).toHaveBeenCalledWith(SESSION.metadata.sessionId, "resent", expect.any(AbortSignal));
  expect(vi.mocked(submitInput).mock.calls).toEqual([
    [SESSION.metadata.sessionId, "resent", "Test input resent"],
    [SESSION.metadata.sessionId, "resent", "Test input resent"],
  ]);
  expect(progressLabel(container, "resent")).toContain("Runner accepted · waiting for agent confirmation");
});

it("keeps authored input when reconnect cannot recover its receipt", async () => {
  vi.mocked(getDispatch).mockRejectedValue(new Error("receipt lookup unavailable"));
  const command = message("offline");
  await (await restoredStore(SESSION.metadata.sessionId)).remember(command);
  vi.mocked(submitInput).mockRejectedValueOnce(new Error("lost reply"));
  const container = await render();
  expect((await openDeliveryDetails(pendingRow(container, "offline"))).textContent).toContain("lost reply");
  await act(async () => window.dispatchEvent(new Event("online")));
  await settleOutbox();

  expect(getDispatch).toHaveBeenCalledWith(SESSION.metadata.sessionId, command.commandId, expect.any(AbortSignal));
  expect(sentIds()).toEqual(["offline"]);
  expect((await openDeliveryDetails(pendingRow(container, "offline"))).textContent).toContain(
    "receipt lookup unavailable"
  );
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands[0].command).toEqual(command);
});

it.each([
  ["missing payload", undefined],
  ["conflicting payload", message("uncertain", "different authored text")],
])("keeps an attempted command after reload with a %s", async (_label, returnedCommand) => {
  const store = await restoredStore(SESSION.metadata.sessionId);
  const command = message("uncertain");
  await store.remember(command);
  expect(await store.markAttempted(command.commandId)).toBe(true);
  vi.mocked(getDispatch).mockResolvedValue(
    dispatchFixture({
      commandId: command.commandId,
      ...COMMAND_TARGET,
      ...(returnedCommand ? { command: returnedCommand } : {}),
      state: DeliveryState.RUNNER_ADMITTED,
    })
  );
  const container = await render();
  expect(sentIds()).toEqual([]);
  expect(getDispatch).toHaveBeenCalledWith(SESSION.metadata.sessionId, command.commandId, expect.any(AbortSignal));
  expect(pendingRow(container, command.commandId).querySelector('[data-stage="unconfirmed"]')).not.toBeNull();
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands[0]).toMatchObject({
    command,
    dispatch: null,
  });
});

it("does not retry an old Session after leaving while its recovery read is pending", async () => {
  const command = message("navigate-during-recovery");
  const store = await restoredStore(SESSION.metadata.sessionId);
  await store.remember(command);
  expect(await store.markAttempted(command.commandId)).toBe(true);
  let finishRecovery!: () => void;
  vi.mocked(getDispatch).mockReturnValueOnce(
    new Promise<null>((resolve) => {
      finishRecovery = () => resolve(null);
    })
  );
  const view = await mountWithTopbar(page());

  await settleOutbox();
  const call = vi.mocked(getDispatch).mock.calls[0];
  expect(call).toEqual([SESSION.metadata.sessionId, command.commandId, expect.any(AbortSignal)]);
  vi.mocked(getSessionListItem).mockImplementation(async (sessionId) =>
    sessionListFixture({ metadata: { ...SESSION.metadata, sessionId } })
  );
  await view.rerender(page(sessionPageState(), { sessionId: "other-session" }));
  expect(call[2]?.aborted).toBe(true);
  await act(async () => finishRecovery());
  expect(submitInput).not.toHaveBeenCalled();
  expect(store.getSnapshot().commands[0]?.command).toEqual(command);
});

it("moves a local control into chronological history once projected and retains its effected outcome", async () => {
  const online = vi.spyOn(navigator, "onLine", "get").mockReturnValue(false);
  await (
    await restoredStore(SESSION.metadata.sessionId)
  ).remember(
    create(CommandSchema, {
      commandId: "inline-model",
      operation: { case: "changeModel", value: { model: "next-model" } },
    })
  );
  const { container, rerender } = await mountWithTopbar(page());
  await settleOutbox();
  const local = pendingRow(container, "inline-model");
  expect(local.closest('[aria-label="Session history"]')).not.toBeNull();
  expect(local.querySelector('[data-stage="local"]')).not.toBeNull();

  const projected = entity({
    case: "command",
    value: {
      operation: Operation.CHANGE_MODEL,
      outcome: SessionViewCommandOutcome.EFFECTED,
      outcomeCursor: 2n,
      outcomeReason: undefined,
      requestedValue: "next-model",
    },
  });
  projected.entityId = "inline-model";
  projected.cursor = 2n;
  await rerender(page(sessionPageState({ rows: [viewState(), projected] })));
  await settleOutbox();
  expect(container.querySelectorAll('[data-command-id="inline-model"]')).toHaveLength(1);
  const settled = pendingRow(container, "inline-model");
  expect(settled).not.toBeNull();
  expect(settled.closest("[data-history-row-key]")).not.toBeNull();
  expect(settled.querySelector('[data-stage="local"]')).toBeNull();
  expect(settled.querySelector(".agentplane-command-check")).not.toBeNull();
  expect(settled.textContent).toContain("Set model: next-model");
  expect((await restoredStore(SESSION.metadata.sessionId)).getSnapshot().commands).toHaveLength(0);
  online.mockRestore();
});

it("shows a server-only pending command as saved, not as a local delivery", async () => {
  const section = await renderServerOnlyChangeModelSection({
    outcome: SessionViewCommandOutcome.PENDING,
    outcomeCursor: undefined,
    outcomeReason: undefined,
    requestedValue: "next-model",
  });
  const pending = pendingRow(section, "test-entity");
  expect(pending.textContent).toContain("Set model: next-model");
  expect(pending.querySelector(".agentplane-command-progress-hit")?.getAttribute("aria-label")).toBe(
    "Runner accepted · waiting for model change"
  );
  expect(pending.textContent).not.toContain("Saved in browser");
  expect(pending.querySelector('[data-stage="admitted"]')).not.toBeNull();
  expect([...section.querySelectorAll("button")].some((button) => button.textContent === "Retry")).toBe(false);
});

it.each([
  [Operation.CHANGE_MODEL, "Model change"],
  [Operation.CHANGE_REASONING_EFFORT, "Reasoning effort change"],
  [Operation.INTERRUPT_TURN, "Turn interrupt"],
  [Operation.COMPACT, "Compact conversation"],
])("places a failed %s command's status in the shared gutter", async (operation, description) => {
  const section = await render(
    sessionPageState({
      rows: [
        viewState(),
        entity({
          case: "command",
          value: {
            operation,
            outcome: SessionViewCommandOutcome.FAILED,
            outcomeCursor: 1n,
            outcomeReason: "Command refused",
          },
        }),
      ],
    })
  );
  const row = pendingRow(section, "test-entity");
  expect(row.querySelector(".agentplane-control-command-bubble")?.textContent).toBe(description);
  const gutter = row.querySelector(".transcript-user-message-aside");
  expect(gutter?.querySelector('[role="alert"]')?.textContent).toBe("Execution failed");
  expect(gutter?.querySelector('[data-stage="failed"] [data-state="failed"]')).not.toBeNull();
  expect((await openDeliveryDetails(row)).textContent).toContain("Command refused");
});

it("renders a server-only no-op control as a settled label, not a progress light", async () => {
  const section = await renderServerOnlyChangeModelSection({
    outcome: SessionViewCommandOutcome.NOOP,
    outcomeCursor: 1n,
    outcomeReason: "model already selected",
    requestedValue: "current-model",
  });
  const row = pendingRow(section, "test-entity");
  expect(row.textContent).toContain("Set model: current-model");
  expect(row.querySelector(".agentplane-command-progress")).toBeNull();
  expect(row.querySelector('[role="status"]')?.textContent).toBe("No-op");
  expect((await openDeliveryDetails(row)).textContent).toContain("model already selected");
});

it("does not repeat a confirmed input at the tail when its message precedes the displayed window", async () => {
  const command = entity({
    case: "command",
    value: { operation: Operation.SUBMIT_INPUT, outcome: SessionViewCommandOutcome.EFFECTED, outcomeCursor: 2n },
  });
  const confirmation = entity({
    case: "confirmedInput",
    value: { originCommandIds: [command.entityId], harnessMessageId: "older-message" },
  });
  const rows = [viewState(), command];
  const container = await render(sessionPageState({ rows, held: [...rows, confirmation] }));
  expect(container.querySelector(".transcript-user-bubble")).toBeNull();
});

it.each([
  ["failed", "failed", "Failed: runner unavailable"],
  ["noop", "noop", "No-op: harness was stopping"],
  ["effected", "confirmed", "Agent confirmed message"],
] as const)("shows a server-only %s input as a persistent right-side message", async (outcome, phase, status) => {
  const reason = outcome === "effected" ? undefined : status.split(": ")[1];
  const container = await render(
    sessionPageState({
      rows: [
        viewState(),
        entity({
          case: "command",
          value: {
            operation: Operation.SUBMIT_INPUT,
            outcome:
              outcome === "failed"
                ? SessionViewCommandOutcome.FAILED
                : outcome === "noop"
                  ? SessionViewCommandOutcome.NOOP
                  : SessionViewCommandOutcome.EFFECTED,
            outcomeCursor: 2n,
            outcomeReason: reason,
            requestedValue: undefined,
            inputRef: reference("failed-input", SessionViewPayloadField.COMMAND_INPUT),
          },
        }),
      ],
    })
  );
  const bubble = container.querySelector<HTMLElement>(`.transcript-user-bubble[data-message-phase="${phase}"]`);
  const plainOutcome = bubble?.parentElement?.querySelector(".agentplane-command-noop");
  expect(plainOutcome?.textContent).toBe(outcome === "noop" ? "No-op" : undefined);
  expect(bubble?.parentElement?.querySelector(".agentplane-command-progress") === null).toBe(outcome === "noop");
  expect(bubble?.parentElement?.querySelectorAll(".agentplane-command-light")).toHaveLength(
    outcome === "effected" || outcome === "noop" ? 0 : 4
  );
  expect(bubble?.parentElement?.querySelectorAll(".agentplane-command-check")).toHaveLength(
    outcome === "effected" ? 1 : 0
  );
  expect(bubble?.parentElement?.querySelector('[role="alert"]')?.textContent).toBe(
    outcome === "failed" ? "Execution failed" : undefined
  );
  const details = reason ? await openDeliveryDetails(bubble!.parentElement!) : undefined;
  expect(details?.textContent).toBe(reason);
  expect(bubble?.parentElement?.querySelector(".agentplane-command-progress-hit")?.getAttribute("aria-label")).toBe(
    outcome === "effected" ? status : undefined
  );
  expect(buttonIn(bubble!.parentElement!, "Dismiss") !== undefined).toBe(outcome !== "effected");
  expect(container.querySelector(`.transcript-user-bubble[data-message-phase="${phase}"]`)).not.toBeNull();
});

it.each([
  [Operation.SUBMIT_INPUT, SessionViewCommandOutcome.FAILED],
  [Operation.SUBMIT_INPUT, SessionViewCommandOutcome.NOOP],
  [Operation.CHANGE_MODEL, SessionViewCommandOutcome.FAILED],
] as const)(
  "hides the exact dismissed History outcome for operation %s and outcome %s across reloads",
  async (operation, outcome) => {
    const stored: BatchGetAcknowledgementsRequest["notices"] = [];
    batchGetAcknowledgements = () => ({ acknowledgements: stored.map((notice) => ({ notice })) });
    acknowledgeNotice = ({ notice }) => {
      if (!notice) throw new Error("Expected a notice");
      stored.push(notice);
      return {};
    };
    const state = (outcomeCursor: bigint) =>
      sessionPageState({
        rows: [
          viewState(),
          entity({
            case: "command",
            value: { operation, outcome, outcomeCursor, outcomeReason: "Harness stopped" },
          }),
        ],
      });
    const before = await render(state(37n));
    const row = pendingRow(before, "test-entity");
    await act(async () => buttonIn(row, "Dismiss")!.click());
    expect(stored).toMatchObject([{ commandId: "test-entity", outcomeCursor: 37n }]);
    expect(row.isConnected).toBe(false);

    const reopened = await render(state(37n));
    expect(reopened.querySelector('[data-command-id="test-entity"]')).toBeNull();
    const updated = await render(state(38n));
    expect(buttonIn(pendingRow(updated, "test-entity"), "Dismiss")).toBeDefined();
  }
);

it("keeps a still-pending sent message out of the pending-commands box, since it renders inline instead", async () => {
  const container = await render(
    sessionPageState({
      rows: [
        viewState(),
        entity({
          case: "command",
          value: {
            operation: Operation.SUBMIT_INPUT,
            outcome: SessionViewCommandOutcome.PENDING,
            outcomeCursor: undefined,
            outcomeReason: undefined,
            requestedValue: undefined,
            inputRef: reference("test-message", SessionViewPayloadField.COMMAND_INPUT),
          },
        }),
      ],
    })
  );
  expect(container.querySelector('[aria-label="Pending commands"]')).toBeNull();
});

/** One element per history row, each holding what the Session view renders for it. */
async function renderHistory(
  segments: SessionViewEntity[],
  live: boolean,
  bodies: Record<string, string> = {},
  inputEchoes: ReadonlyMap<string, string> = new Map(),
  loading: ReadonlySet<string> = new Set(),
  onInputEchoLoaded?: (commandId: string) => void
): Promise<HTMLElement[]> {
  const container = await renderWithMantine(
    <SessionHistorySyncContext.Provider value={serving(new Map(Object.entries(bodies)), new Map(), loading)}>
      <RetainedDisclosureProvider>
        {historyRows(segments).map((row) => (
          <section key={rowKey(row)}>
            <HistoryRowView
              sessionId="test-session"
              row={row}
              live={() => live}
              inputEchoes={inputEchoes}
              onInputEchoLoaded={onInputEchoLoaded}
            />
          </section>
        ))}
      </RetainedDisclosureProvider>
    </SessionHistorySyncContext.Provider>
  );
  return [...container.querySelectorAll("section")];
}

async function renderServerOnlyChangeModelSection(value: {
  outcome: SessionViewCommandOutcome;
  outcomeCursor: bigint | undefined;
  outcomeReason: string | undefined;
  requestedValue: string | undefined;
}): Promise<HTMLElement> {
  const [section] = await renderHistory(
    [
      entity({
        case: "command",
        value: { operation: Operation.CHANGE_MODEL, ...value },
      }),
    ],
    false
  );
  return section;
}

function pendingInput(id: string, cursor: string): SessionViewEntity {
  const row = entity({
    case: "command",
    value: {
      operation: Operation.SUBMIT_INPUT,
      outcome: SessionViewCommandOutcome.PENDING,
      outcomeCursor: undefined,
      outcomeReason: undefined,
      requestedValue: undefined,
      inputRef: reference(id, SessionViewPayloadField.COMMAND_INPUT),
    },
  });
  row.entityId = id;
  row.cursor = BigInt(cursor);
  row.revisionCursor = BigInt(cursor);
  return row;
}

it("uses this browser's submitted text while the echo loads and leaves remote input loading", async () => {
  const localId = "local-input";
  const remoteId = "remote-input";
  const sections = await renderHistory(
    [pendingInput(localId, "1"), pendingInput(remoteId, "2")],
    false,
    {},
    new Map([[localId, "Text submitted by this browser."]]),
    new Set([`${localId}:command_input`, `${remoteId}:command_input`])
  );
  const local = sections.find((section) => section.querySelector(`[data-command-id="${localId}"]`))!;
  const remote = sections.find((section) => section.querySelector(`[data-command-id="${remoteId}"]`))!;

  expect(local.querySelector(".transcript-verbatim")?.textContent).toBe("Text submitted by this browser.");
  const waiting = (section: Element) =>
    section.querySelector('[role="status"][aria-label="Waiting for Complete revision"]');
  expect(waiting(local)).toBeNull();
  expect(waiting(remote)).not.toBeNull();
});

it("replaces locally known text with the service echo once that payload arrives", async () => {
  const onInputEchoLoaded = vi.fn();
  const [section] = await renderHistory(
    [pendingInput("local-input", "1")],
    false,
    { "local-input:command_input": "Text returned by the service." },
    new Map([["local-input", "Text submitted by this browser."]]),
    new Set(),
    onInputEchoLoaded
  );

  expect(section.querySelector(".transcript-verbatim")?.textContent).toBe("Text returned by the service.");
  expect(onInputEchoLoaded).toHaveBeenCalledWith("local-input");
});

it.each(["Bash", "commandExecution"])(
  "does not mark a failed %s shell call as a failed compacted run",
  async (toolName) => {
    const [run] = await renderHistory(
      [
        testItem(1, ItemKind.TOOL_CALL, {
          toolName: toolName,
          completion: { case: "tool", value: { succeeded: false } },
        }),
        testItem(2, ItemKind.REASONING, {}, { textRef: reference("entity-2", SessionViewPayloadField.TEXT) }),
      ],
      false,
      { "entity-2:text": "A command may exit nonzero as part of normal investigation." }
    );

    const summary = run.querySelector(".ui-disclosure-summary")!;
    expect(summary.querySelector('[role="img"][aria-label="Failed"]')).toBeNull();
  }
);

it("folds a run of tool calls and reasoning behind its summary until it is opened", async () => {
  const [run] = await renderHistory(
    [
      testItem(1, ItemKind.TOOL_CALL, {
        toolName: "test-read",
        completion: { case: "tool", value: { succeeded: true } },
      }),
      testItem(2, ItemKind.REASONING, {}, { textRef: reference("test-entity-2", SessionViewPayloadField.TEXT) }),
      testItem(3, ItemKind.TOOL_CALL, {
        toolName: "test-shell",
        completion: { case: "tool", value: { succeeded: false } },
      }),
    ],
    false,
    { "test-entity-2:text": "The plan is to **inspect** the evidence." }
  );
  const summary = run.querySelector(".ui-disclosure-summary")!;
  expect(summary.textContent).toContain("2 tool calls, 1 reasoning step");
  expect(summary.querySelector('[role="img"][aria-label="Failed"]')).not.toBeNull();
  expect(run.textContent).not.toContain("test-read");

  await toggle(summary);
  expect(run.textContent).toContain("test-read");
  expect(run.textContent).toContain("test-shell");
  expect(run.textContent).toContain("The plan is to inspect the evidence.");
  expect(run.querySelector(".transcript-step-preview strong")?.textContent).toBe("inspect");
  // Each step keeps its own evidence; the run is not an entity and has none.
  expect(run.querySelectorAll('button[aria-label="Evidence"]')).toHaveLength(3);
});

it("marks an unfinished run as streaming in the live turn, and as incomplete once that is over", async () => {
  const segments = [
    testItem(1, ItemKind.REASONING, { completion: { case: undefined } }),
    testItem(2, ItemKind.TOOL_CALL),
  ];
  const [live] = await renderHistory(segments, true);
  expect(live.querySelector('.ui-disclosure-summary [role="img"]')?.getAttribute("aria-label")).toBe("Streaming");
  const [retained] = await renderHistory(segments, false);
  expect(retained.querySelector('.ui-disclosure-summary [role="img"]')?.getAttribute("aria-label")).toBe("Incomplete");
});

it("puts a live assistant-text cursor inline after its Markdown body", async () => {
  const body = "The answer is still being written.";
  const [row] = await renderHistory(
    [
      testItem(
        1,
        ItemKind.ASSISTANT_TEXT,
        { completion: { case: undefined } },
        { textRef: reference("streaming-reply", SessionViewPayloadField.TEXT) }
      ),
    ],
    true,
    { "streaming-reply:text": body }
  );
  const cursor = row.querySelector<HTMLElement>(".ui-streaming-cursor");

  expect(cursor?.getAttribute("aria-label")).toBe("Streaming");
  expect(cursor?.getAttribute("data-character")).toBe(STREAMING_CURSOR);
  expect(cursor?.closest(".ui-markdown")).not.toBeNull();
  expect(cursor?.parentElement?.textContent?.trimEnd()).toBe(body);
});

it("shows a lone tool call directly and opens its details with one click", async () => {
  const [row] = await renderHistory(
    [
      testItem(
        1,
        ItemKind.TOOL_CALL,
        { toolName: "test-read", completion: { case: "tool", value: { succeeded: true } } },
        {
          argumentsRef: reference("single-tool", SessionViewPayloadField.ARGUMENTS),
        }
      ),
    ],
    false,
    { "single-tool:arguments": '{"path":"test-file.txt"}' }
  );
  expect(row.querySelector(".transcript-step-title")?.textContent).toBe("test-read");
  expect(row.querySelectorAll(".ui-disclosure-summary")).toHaveLength(1);
  const summary = row.querySelector(".ui-disclosure-summary")!;
  await toggle(summary);
  expect(summary.getAttribute("aria-expanded")).toBe("true");
  expect(row.textContent).toContain("test-file.txt");
});

describe("recovery presentation", () => {
  it.each([RecoveryDisposition.RETAINED, RecoveryDisposition.REVISED, RecoveryDisposition.UNKNOWN])(
    "does not revive an interrupted reply's streaming cursor for recovery %s",
    async (recovery) => {
      const [row] = await renderHistory(
        [
          testItem(
            1,
            ItemKind.ASSISTANT_TEXT,
            { completion: { case: undefined }, recovery },
            { textRef: reference("recovered-reply", SessionViewPayloadField.TEXT) }
          ),
        ],
        true,
        { "recovered-reply:text": "Interrupted reply" }
      );
      expect(row.querySelector(".ui-streaming-cursor")).toBeNull();
      expect(row.querySelector('[aria-label="Interrupted"]')).not.toBeNull();
    }
  );
});

it.each([COMMAND_TARGET.environmentUid, ""])(
  "reads an older original for Environment %s when the History window is unavailable",
  async (environmentUid) => {
    const sid = SESSION.metadata.sessionId;
    const old = {
      sessionId: sid,
      commandId: "older",
      environmentUid,
      state: DeliveryState.UNKNOWN,
      operation: Operation.SUBMIT_INPUT,
      reason: "runner disconnected before confirmation",
    };
    const latest = { ...old, commandId: "newer", state: DeliveryState.RUNNER_ADMITTED, reason: "" };
    vi.mocked(listSessionDispatches).mockImplementation(async (_, options) =>
      create(ListSessionDispatchesResponseSchema, {
        dispatches: [options?.pageToken ? old : latest],
        nextPageToken: options?.pageToken ? "" : "second",
      })
    );
    vi.mocked(getDispatch).mockResolvedValue({
      ...dispatchReceipt("older", DeliveryState.UNKNOWN, old.reason, "2026-01-01T00:00:00Z"),
      ...old,
      command: message("older"),
    });
    const container = await render(sessionPageState({ windowError: "History unavailable" }));
    await act(async () => button(container, "More").click());
    const item = menuItem([...document.querySelectorAll('[role="menuitem"]')], "Delivery history");
    await act(async () => (item as HTMLElement).click());
    const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("newer");
    expect(getDispatch).not.toHaveBeenCalled();
    await act(async () => buttonIn(dialog, "Older")!.click());
    expect(dialog.textContent).toContain("Outcome unknown");
    expect(dialog.textContent).toContain(old.reason);
    await act(async () => buttonIn(dialog, "Show original command")!.click());
    expect(dialog.textContent).toContain("Test input older");
    expect(getDispatch).toHaveBeenCalledWith(sid, "older", expect.any(AbortSignal));
    expect(submitInput).not.toHaveBeenCalled();
  }
);

it("keeps delivery history reachable before the conversation has any History window", async () => {
  vi.mocked(listSessionDispatches).mockResolvedValue(create(ListSessionDispatchesResponseSchema));
  const container = await render({ ...sessionPageState(), window: null, error: "History offline" });
  expect(container.textContent).toContain("History offline");
  await act(async () => buttonIn(container, "Delivery history")!.click());
  expect(document.querySelector('[role="dialog"]')?.textContent).toContain("No retained receipts.");
});

async function restoredStore(session: string) {
  const store = new LocalCommands(session);
  await store.ready;
  return store;
}
