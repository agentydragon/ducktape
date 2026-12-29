import type { ActionRequest } from "../../../action_service/api/action_service_pb";
import { actionArguments, actionIdentity, actionPresentation } from "../presentation";
import { githubTitles } from "../schemas/github/titles";
import { gmailTitles } from "../schemas/gmail_titles";
import { grocyTitles } from "../schemas/grocy_titles";
import { homeAssistantTitles } from "../schemas/home_assistant_titles";
import { tanaTitles } from "../schemas/tana_titles";
import { fixedActionNotification, type NotificationTarget, targetId } from "./common";
import {
  environmentActionGroup,
  environmentNotificationFormatters,
  environmentNotificationTargets,
} from "./environments";
import { historyActionGroup, historyNotificationFormatters, historyNotificationTargets } from "./history";
import { sessionActionGroup, sessionNotificationFormatters, sessionNotificationTargets } from "./sessions";
import { createBranchNotification } from "./github/create_branch";
import { createPullRequestNotification } from "./github/create_pull_request";
import { pushFilesNotification } from "./github/push_files";
import { updatePullRequestNotification } from "./github/update_pull_request";
import { eventsListNotification } from "./kubernetes_admin/events_list";
import { podsDeleteNotification } from "./kubernetes_admin/pods_delete";
import { podsExecNotification } from "./kubernetes_admin/pods_exec";
import { podsGetNotification } from "./kubernetes_admin/pods_get";
import { podsLogNotification } from "./kubernetes_admin/pods_log";
import { podsInNamespaceNotification } from "./kubernetes_admin/pods_list_in_namespace";
import { resourcesCreateOrUpdateNotification } from "./kubernetes_admin/resources_create_or_update";
import { resourcesDeleteNotification } from "./kubernetes_admin/resources_delete";
import { resourcesGetNotification } from "./kubernetes_admin/resources_get";
import { resourcesListNotification } from "./kubernetes_admin/resources_list";
import { sandboxExecNotification } from "./sandbox/exec";
import { sshExecNotification } from "./ssh/exec";
import { gmailThreadLabelsNotification, tanaMoveNodeNotification } from "./integration_previews";
import type { ActionNotificationContent, ActionNotificationFormatter, ActionNotificationParts } from "./types";

export { notificationPreviewKind } from "./integration_previews";

const resourceScaleNotification: ActionNotificationFormatter = (request) => {
  const args = actionArguments(request);
  const mutation = args !== null && typeof args === "object" && "scale" in args && Number.isSafeInteger(args.scale);
  return fixedActionNotification(mutation ? "Set Kubernetes replica count" : "Review Kubernetes resource scale")(
    request
  );
};

function fixedNotifications(
  titles: Readonly<Record<string, string>>
): ReadonlyMap<string, ActionNotificationFormatter> {
  return new Map(Object.entries(titles).map(([name, title]) => [name, fixedActionNotification(title)]));
}

// This registry intentionally stays parallel to the React presentation registry. The service
// worker imports this module, so notification formatters must remain React-free.
export const ACTION_NOTIFICATION_FORMATTERS: ReadonlyMap<
  string,
  ReadonlyMap<string, ActionNotificationFormatter>
> = new Map([
  [
    "kubernetes_admin",
    new Map([
      ["resources_create_or_update", resourcesCreateOrUpdateNotification],
      ["resources_get", resourcesGetNotification],
      ["resources_delete", resourcesDeleteNotification],
      ["pods_delete", podsDeleteNotification],
      ["pods_list_in_namespace", podsInNamespaceNotification],
      ["pods_exec", podsExecNotification],
      ["pods_get", podsGetNotification],
      ["pods_log", podsLogNotification],
      ["resources_list", resourcesListNotification],
      ["events_list", eventsListNotification],
      ["pods_list", fixedActionNotification("List Pods across namespaces")],
      ["namespaces_list", fixedActionNotification("List Kubernetes namespaces")],
      ["projects_list", fixedActionNotification("List OpenShift projects")],
      ["nodes_log", fixedActionNotification("View Kubernetes Node logs")],
      ["nodes_stats_summary", fixedActionNotification("Read Kubernetes Node statistics")],
      ["nodes_top", fixedActionNotification("Read Kubernetes Node metrics")],
      ["pods_top", fixedActionNotification("Read Kubernetes Pod metrics")],
      ["pods_run", fixedActionNotification("Run Kubernetes Pod")],
      ["resources_scale", resourceScaleNotification],
      ["configuration_view", fixedActionNotification("Read Kubernetes configuration")],
    ]),
  ],
  ["contract:grocy", fixedNotifications(grocyTitles)],
  [
    "contract:github",
    new Map([
      ["push_files", pushFilesNotification],
      ["update_pull_request", updatePullRequestNotification],
      ["create_branch", createBranchNotification],
      ["create_pull_request", createPullRequestNotification],
      ["create_or_update_file", fixedActionNotification("Write GitHub file")],
      ["delete_file", fixedActionNotification("Delete GitHub file")],
      ...fixedNotifications(githubTitles),
    ]),
  ],
  [
    "contract:gmail",
    new Map([
      ["drafts_create", fixedActionNotification("Gmail: Draft email")],
      ...fixedNotifications(gmailTitles),
      ["threads_modify_labels", gmailThreadLabelsNotification],
    ]),
  ],
  [environmentActionGroup, environmentNotificationFormatters],
  [sessionActionGroup, sessionNotificationFormatters],
  [historyActionGroup, historyNotificationFormatters],
  ["home_assistant", fixedNotifications(homeAssistantTitles)],
  [
    "contract:google_calendar",
    new Map([
      ["create_event", fixedActionNotification("Create Google Calendar event")],
      ["delete_event", fixedActionNotification("Delete Google Calendar event")],
      ["get_event", fixedActionNotification("Read Google Calendar event")],
      ["list_event_instances", fixedActionNotification("List Google Calendar event occurrences")],
      ["list_events", fixedActionNotification("Read Google Calendar agenda")],
      ["update_event", fixedActionNotification("Update Google Calendar event")],
    ]),
  ],
  [
    "sandbox",
    new Map([
      ["exec", sandboxExecNotification],
      ["create", fixedActionNotification("Create Sandbox")],
      ["dispose", fixedActionNotification("Dispose Sandbox")],
      ["get", fixedActionNotification("Inspect Sandbox")],
      ["get_template", fixedActionNotification("Inspect Sandbox template")],
      ["list", fixedActionNotification("List Sandboxes")],
    ]),
  ],
  [
    "ssh",
    new Map([
      ["exec", sshExecNotification],
      ["list_targets", fixedActionNotification("List SSH targets")],
    ]),
  ],
  [
    "contract:shell",
    new Map([
      ["ssh_exec", sshExecNotification],
      ["pods_exec", podsExecNotification],
    ]),
  ],
  [
    "contract:tana",
    new Map([
      ["get_or_create_calendar_node", fixedActionNotification("Get or create calendar node")],
      ["move_node", tanaMoveNodeNotification],
      ...Array.from(tanaTitles, ([name, title]) => [name, fixedActionNotification(title)] as const),
    ]),
  ],
]);

const NOTIFICATION_TARGETS: ReadonlyMap<string, ReadonlyMap<string, NotificationTarget>> = new Map([
  [environmentActionGroup, environmentNotificationTargets],
  [sessionActionGroup, sessionNotificationTargets],
  [historyActionGroup, historyNotificationTargets],
]);

/** The existing record the request's notification names, for the service worker to look up by ID. Its current
 * name, keyed by that ID, goes to `formatActionNotification`. */
export function notificationTarget(
  request: ActionRequest
): { kind: NotificationTarget["kind"]; id: string } | undefined {
  const target = actionPresentation(NOTIFICATION_TARGETS, actionIdentity(request));
  const id = target && targetId(request, target);
  return id ? { kind: target.kind, id } : undefined;
}

/** Format a pending Action for the OS notification surface. Unknown Actions use only their
 * caller-authored summary and description; arbitrary arguments can be large or sensitive. */
export function formatActionNotification(
  request: ActionRequest,
  names?: ReadonlyMap<string, string>
): ActionNotificationContent {
  const action = actionIdentity(request);
  const parts = actionPresentation(ACTION_NOTIFICATION_FORMATTERS, action)?.(request, names) ?? fallbackParts(request);
  return {
    title: combineNotificationTitle(request.title, parts.actionTitle),
    text: parts.text,
  };
}

function fallbackParts(request: ActionRequest): ActionNotificationParts {
  const action = actionIdentity(request);
  return {
    actionTitle: `${action.group} / ${action.name}`,
    text: request.description ?? "Action requires approval",
  };
}

function normalizeTitle(title: string): string {
  return title
    .toLowerCase()
    .replace(/[^\p{L}\p{N}]+/gu, " ")
    .trim();
}

/** Compose caller context and the Action's description once for every notification. */
function combineNotificationTitle(requestTitle: string, actionTitle: string): string {
  const request = requestTitle.trim();
  if (request === "") return actionTitle;
  if (normalizeTitle(request) === normalizeTitle(actionTitle)) return request;
  return `${request} · ${actionTitle}`;
}
