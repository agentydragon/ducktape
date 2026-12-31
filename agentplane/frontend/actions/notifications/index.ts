import type { ActionRequest } from "../../../action_service/api/action_service_pb";
import { actionArguments, actionIdentity, actionPresentation } from "../presentation";
import { githubTitles } from "../schemas/github/titles";
import { gmailTitles } from "../schemas/gmail_titles";
import { grocyTitles } from "../schemas/grocy_titles";
import { homeAssistantTitles } from "../schemas/home_assistant_titles";
import { tanaTitles } from "../schemas/tana_titles";
import { describedNotification, fixedActionNotification } from "./common";
import { environmentEntry, environmentNotificationFormatters } from "./environments";
import { historyWaitActionGroup } from "../reads/history_wait";
import { historyEntry, historyNotificationFormatters } from "./history";
import { historyWaitNotificationFormatters } from "./history_wait";
import { policyNotificationEntry } from "./policy";
import { sessionEntry, sessionNotificationFormatters } from "./sessions";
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
import type {
  ActionNotificationContent,
  ActionNotificationFormatter,
  ActionNotificationParts,
  RecordNames,
} from "./types";

export { notificationPreviewKind } from "./integration_previews";

const resourceScaleNotification: ActionNotificationFormatter = (request) => {
  const args = actionArguments(request);
  const mutation = args !== null && typeof args === "object" && "scale" in args && Number.isSafeInteger(args.scale);
  return describedNotification(request, mutation ? "Set Kubernetes replica count" : "Review Kubernetes resource scale");
};

function fixedNotifications(
  titles: Readonly<Record<string, string>>
): ReadonlyMap<string, ActionNotificationFormatter> {
  return new Map(Object.entries(titles).map(([name, title]) => [name, fixedActionNotification(title)]));
}

function commandFormatter(
  format: (request: ActionRequest) => ActionNotificationParts | null
): ActionNotificationFormatter {
  return Object.assign(format, { hasCompletePreview: (request: ActionRequest) => format(request) !== null });
}

const podsExec = commandFormatter(podsExecNotification);
const sshExec = commandFormatter(sshExecNotification);
const sandboxExec = commandFormatter(sandboxExecNotification);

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
      ["pods_exec", podsExec],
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
  environmentEntry(environmentNotificationFormatters),
  sessionEntry(sessionNotificationFormatters),
  policyNotificationEntry,
  historyEntry(historyNotificationFormatters),
  [historyWaitActionGroup, historyWaitNotificationFormatters],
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
      ["exec", sandboxExec],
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
      ["exec", sshExec],
      ["list_targets", fixedActionNotification("List SSH targets")],
    ]),
  ],
  [
    "contract:shell",
    new Map([
      ["ssh_exec", sshExec],
      ["pods_exec", podsExec],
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

// Without lookups, each record a notification names goes by its ID.
const unresolvedRecords: RecordNames = {
  environmentName: () => Promise.resolve(undefined),
  volume: () => Promise.resolve(undefined),
  sessionTitle: () => Promise.resolve(undefined),
};

/** Format a pending Action for the OS notification surface. Unknown Actions use only their
 * caller-authored summary and description; arbitrary arguments can be large or sensitive. */
export async function formatActionNotification(
  request: ActionRequest,
  previews?: ReadonlyMap<string, string>,
  records: RecordNames = unresolvedRecords
): Promise<ActionNotificationContent> {
  const action = actionIdentity(request);
  const parts =
    (await actionPresentation(ACTION_NOTIFICATION_FORMATTERS, action)?.(request, previews, records)) ??
    fallbackParts(request);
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
