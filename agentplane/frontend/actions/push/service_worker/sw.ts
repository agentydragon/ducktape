import { fromBinary } from "@bufbuild/protobuf";
import { ActionState, Verdict, type ActionRequest } from "../../../../action_service/api/action_service_pb";
import { ApprovalPushSchema } from "../../../../action_service/api/web_push_service_pb";
import { decideActionById, getAction, getIntegrationPreviewNames, listActionRequests } from "../../client";
import { notificationDecision } from "../../notifications/decision";
import { formatActionNotification, notificationPreviewKind } from "../../notifications";
import { executionPrincipal } from "../../presentation";
import { notificationPreviewsEnabled } from "../preview_preference";
import { recordNames } from "../record_names";

interface DecisionNotice {
  kind: "show";
  action_id: string;
  version: string;
}

type NoticeData = DecisionNotice | { kind: "review"; url: string } | { kind: "summary" };

// The worker is checked against WebWorker globals, not the frontend's document globals.
declare const self: ServiceWorkerGlobalScope;

// TypeScript's standard libraries do not declare these notification options yet, despite their use by
// ServiceWorkerRegistration.showNotification(). Augment only the missing options fields.
declare global {
  interface NotificationOptions {
    actions?: Array<{ action: string; title: string }>;
    renotify?: boolean;
  }
}

// Chrome (Android especially) revokes notification permission from origins whose notifications it
// judges spammy: many shown, few engaged with. So there is exactly one Agentplane notification,
// rebuilt from the Actions currently waiting, rather than one per Action plus a notice per outcome.
const PENDING_TAG = "agentplane-pending";
const LISTED_TITLES = 3;
// Names of the operator's own Environments and Sessions are not previews of private content, so they need no opt-in.
const RECORD_LOOKUP_TIMEOUT_MS = 3000;
let pendingRevision = 0;

function detailsUrl(requestId: string): string {
  return `/#/actions/${encodeURIComponent(requestId)}`;
}

async function fetchPending(): Promise<ActionRequest[] | null> {
  try {
    return await listActionRequests(ActionState.DECISION_PENDING, fetch);
  } catch {
    /* Offline delivery still opens the app without offering stale decisions. */
  }
  return null;
}

async function closePending(revision: number): Promise<void> {
  const notices = await self.registration.getNotifications({ tag: PENDING_TAG });
  if (revision !== pendingRevision) return;
  for (const notification of notices) notification.close();
}

async function dismissFromWatch(): Promise<void> {
  // A slow tab may report an older snapshot. Recheck before invalidating an in-flight preview.
  const revision = pendingRevision;
  const pending = await fetchPending();
  if (revision === pendingRevision && pending?.length === 0) await closePending(++pendingRevision);
}

self.addEventListener("message", (event) => {
  if (event.data === "agentplane-actions-empty") event.waitUntil(dismissFromWatch());
  // CLEANUP(added 2026-12-31): Remove the rollout probe once the staging sender no longer sends JSON.
  if (event.data === "agentplane-approval-push-format") event.ports[0]?.postMessage("protobuf-v1");
});

async function showPending(change: "show" | "retract"): Promise<void> {
  // Push services can deliver pushes late, out of order, or collapsed, so the message only says
  // that something changed. Current authority decides what is shown; an expired session gets a
  // generic notification that deep-links to reauthentication, never decision buttons.
  const revision = ++pendingRevision;
  const pending = await fetchPending();
  if (revision !== pendingRevision) return;
  const options: NotificationOptions = {
    tag: PENDING_TAG,
    requireInteraction: pending !== null || change === "show",
    silent: change === "retract",
    renotify: change === "show",
  };
  if (pending === null) {
    await self.registration.showNotification("Agentplane", {
      ...options,
      body: "Could not check for waiting Actions. Open Agentplane to retry.",
      data: { kind: "summary" } satisfies NoticeData,
    });
    return;
  }
  if (pending.length === 0) {
    // An already queued push can arrive after the last decision.
    await closePending(revision);
    return;
  }

  if (pending.length === 1) {
    const [request] = pending;
    const kind = notificationPreviewKind(request);
    const previews = kind ? await integrationPreviewNames(kind, request) : undefined;
    const content = await formatActionNotification(
      request,
      previews,
      recordNames(AbortSignal.timeout(RECORD_LOOKUP_TIMEOUT_MS))
    );
    if (revision !== pendingRevision) return;
    const decision = notificationDecision(request);
    // A request without a profile has no recorded execution principal. It can still announce
    // that review is needed, but only a profiled read with complete scope gets decision buttons.
    if (!decision || !request.executionProfile) {
      const principal = executionPrincipal(request);
      const review = "Open Agentplane to review the selected principal before deciding.";
      const profile = request.executionProfile;
      await self.registration.showNotification(content.title, {
        ...options,
        body: profile
          ? `${content.text}\nExecution profile: ${profile.id}. ${principal?.operatorIdentityUid ? `Runs as ${principal.label}.\n` : ""}${review}`
          : decision
            ? `${decision.body ?? content.text}\nOpen Agentplane to review the full request.`
            : "Open Agentplane to review the full request",
        data: { kind: "review", url: detailsUrl(request.id) } satisfies NoticeData,
      });
      return;
    }
    await self.registration.showNotification(content.title, {
      ...options,
      body: decision.body ?? content.text,
      actions: [
        { action: "approve", title: "Approve" },
        { action: "deny", title: "Deny" },
      ],
      data: { kind: "show", action_id: request.id, version: request.version.toString() } satisfies NoticeData,
    });
  } else {
    const records = recordNames(AbortSignal.timeout(RECORD_LOOKUP_TIMEOUT_MS));
    const listed = await Promise.all(
      pending.slice(0, LISTED_TITLES).map((request) => formatActionNotification(request, undefined, records))
    );
    if (revision !== pendingRevision) return;
    await self.registration.showNotification(`${pending.length} Actions waiting`, {
      ...options,
      body: listed.map(({ title }) => title).join("\n"),
      data: { kind: "summary" } satisfies NoticeData,
    });
  }
}

async function integrationPreviewNames(
  kind: "gmail" | "tana",
  request: ActionRequest
): Promise<ReadonlyMap<string, string> | undefined> {
  if (!(await notificationPreviewsEnabled())) return undefined;
  const names = await getIntegrationPreviewNames(kind, request.id).catch(() => undefined);
  // The browser can opt out while the lookup runs.
  return names && (await notificationPreviewsEnabled()) ? names : undefined;
}

async function handlePush(data: PushMessageData): Promise<void> {
  const bytes = new Uint8Array(data.arrayBuffer());
  // CLEANUP(added 2026-12-31): Drop JSON after all staging Action Service replicas and rollback images send protobuf
  // and JSON queued before the last legacy send has expired. Legacy json.Marshal starts its payload with '{'.
  if (bytes[0] === 0x7b) {
    const legacy = data.json() as { kind?: unknown };
    if (legacy.kind === "show" || legacy.kind === "retract") return showPending(legacy.kind);
    throw new Error("Unrecognized JSON approval push");
  }
  const change = fromBinary(ApprovalPushSchema, bytes).change.case;
  if (change === undefined) throw new Error("Approval push has no change");
  return showPending(change);
}

self.addEventListener("push", (event) => {
  if (event.data) event.waitUntil(handlePush(event.data));
});

async function decideFromNotice(notice: DecisionNotice, verdict: Verdict): Promise<void> {
  try {
    // A saved notification can outlive a change in scope or principal, including a newly required profile.
    const current = await getAction(notice.action_id, fetch);
    const reviewedVersion = BigInt(notice.version);
    if (
      current.id === notice.action_id &&
      current.state === ActionState.DECISION_PENDING &&
      current.version === reviewedVersion &&
      current.executionProfile !== undefined &&
      notificationDecision(current)
    ) {
      await decideActionById(notice.action_id, reviewedVersion, verdict, fetch);
      return;
    }
  } catch {
    // A failed read or decision also needs review in the app.
  }
  await self.clients.openWindow(detailsUrl(notice.action_id));
}

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const notice = event.notification.data as NoticeData | null;
  if (notice?.kind === "review") {
    event.waitUntil(self.clients.openWindow(notice.url));
  } else if (notice?.kind === "show" && (event.action === "approve" || event.action === "deny")) {
    event.waitUntil(decideFromNotice(notice, event.action === "approve" ? Verdict.ALLOW : Verdict.DENY));
  } else {
    event.waitUntil(self.clients.openWindow("/#/actions"));
  }
});

self.addEventListener("install", (event) => event.waitUntil(self.skipWaiting()));
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));
