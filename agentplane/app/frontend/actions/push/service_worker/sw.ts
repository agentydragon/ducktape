import {
  ActionState,
  Verdict,
  type ActionRequest,
} from "../../../../../action_service/api/contracts/action_service_pb";
import { decideActionById, getAction, getIntegrationPreviewNames, listActionRequests } from "../../client";
import { notificationDecision } from "../../notifications/decision";
import { formatActionNotification, notificationPreviewKind } from "../../notifications";
import { notificationPreviewsEnabled } from "../preview_preference";

// A push only invalidates the pending list. Clicks use the version shown by this worker.
interface PushMessage {
  kind: "show" | "retract";
}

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

async function showPending(message: PushMessage): Promise<void> {
  // Push services can deliver pushes late, out of order, or collapsed, so the message only says
  // that something changed. Current authority decides what is shown; an expired session gets a
  // generic notification that deep-links to reauthentication, never decision buttons.
  const revision = ++pendingRevision;
  const pending = await fetchPending();
  if (revision !== pendingRevision) return;
  const options: NotificationOptions = {
    tag: PENDING_TAG,
    requireInteraction: true,
    renotify: message.kind === "show",
  };
  if (pending === null) {
    await self.registration.showNotification("Agentplane", {
      ...options,
      body: "Open Agentplane to review waiting Actions",
      data: { kind: "summary" } satisfies NoticeData,
    });
    return;
  }
  if (pending.length === 0) {
    // Every push must show something, or Chrome shows its own "updated in the background" notice.
    await self.registration.showNotification("Agentplane", { tag: PENDING_TAG, silent: true });
    const notices = await self.registration.getNotifications({ tag: PENDING_TAG });
    if (revision !== pendingRevision) return;
    for (const notification of notices) notification.close();
    return;
  }

  options.silent = message.kind === "retract";
  if (pending.length === 1) {
    const [request] = pending;
    const kind = notificationPreviewKind(request);
    const names =
      kind && (await notificationPreviewsEnabled())
        ? await getIntegrationPreviewNames(kind, request.id).catch(() => undefined)
        : undefined;
    const includeNames = names && (await notificationPreviewsEnabled());
    if (revision !== pendingRevision) return;
    const content = formatActionNotification(request, includeNames ? names : undefined);
    const decision = notificationDecision(request);
    if (!decision) {
      await self.registration.showNotification(content.title, {
        ...options,
        body: !request.executionProfile
          ? "Open Agentplane to review the full request"
          : `${content.text}\nExecution profile: ${request.executionProfile.id}. Open Agentplane to review the selected principal before deciding.`,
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
    await self.registration.showNotification(`${pending.length} Actions waiting`, {
      ...options,
      body: pending
        .slice(0, LISTED_TITLES)
        .map((request) => formatActionNotification(request).title)
        .join("\n"),
      data: { kind: "summary" } satisfies NoticeData,
    });
  }
}

self.addEventListener("push", (event) => {
  if (!event.data) return;
  event.waitUntil(showPending(event.data.json() as PushMessage));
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
