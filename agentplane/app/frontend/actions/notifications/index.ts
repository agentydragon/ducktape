import type { ActionRequest } from "../../../../action_service/api/contracts/action_service_pb";
import { actionArguments, actionIdentity, actionPresentation } from "../presentation";
import { grocyTitles } from "../schemas/grocy_titles";
import { homeAssistantTitles } from "../schemas/home_assistant_titles";
import { tanaTitles } from "../schemas/tana_titles";
import { fixedActionNotification } from "./common";
import { environmentNotificationFormatters } from "./environments";
import { historyNotificationFormatters } from "./history";
import { sessionNotificationFormatters } from "./sessions";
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
      ["search_pull_requests", fixedActionNotification("Search GitHub pull requests")],
      ["update_pull_request_branch", fixedActionNotification("Update GitHub pull request branch")],
      ["list_pull_requests", fixedActionNotification("List GitHub pull requests")],
      ["pull_request_read", fixedActionNotification("Read GitHub pull request")],
      ["merge_pull_request", fixedActionNotification("Merge GitHub pull request")],
      ["request_copilot_review", fixedActionNotification("Request Copilot review")],
      ["pull_request_review_write", fixedActionNotification("Change GitHub pull request review")],
      ["add_comment_to_pending_review", fixedActionNotification("Comment on pending GitHub review")],
      ["add_reply_to_pull_request_comment", fixedActionNotification("Reply or react to GitHub review comment")],
      ["issue_read", fixedActionNotification("Read GitHub issue")],
      ["list_issues", fixedActionNotification("List GitHub issues")],
      ["search_issues", fixedActionNotification("Search GitHub issues")],
      ["issue_write", fixedActionNotification("Change GitHub issue")],
      ["sub_issue_write", fixedActionNotification("Change GitHub sub-issue relationship")],
      ["add_issue_comment", fixedActionNotification("Comment or react on GitHub issue")],
      ["update_issue_comment", fixedActionNotification("Edit GitHub issue comment")],
      ["list_issue_fields", fixedActionNotification("List GitHub issue fields")],
      ["list_issue_types", fixedActionNotification("List GitHub issue types")],
      ["get_label", fixedActionNotification("Read GitHub issue label")],
      ["create_repository", fixedActionNotification("Create GitHub repository")],
      ["fork_repository", fixedActionNotification("Fork GitHub repository")],
      ["get_file_contents", fixedActionNotification("Read GitHub repository contents")],
      ["get_commit", fixedActionNotification("Read GitHub commit")],
      ["list_commits", fixedActionNotification("List GitHub commits")],
      ["list_branches", fixedActionNotification("List GitHub branches")],
      ["list_tags", fixedActionNotification("List GitHub tags")],
      ["get_tag", fixedActionNotification("Read GitHub tag")],
      ["list_releases", fixedActionNotification("List GitHub releases")],
      ["get_latest_release", fixedActionNotification("Read latest GitHub release")],
      ["get_release_by_tag", fixedActionNotification("Read GitHub release by tag")],
      ["search_commits", fixedActionNotification("Search GitHub commits")],
      ["get_me", fixedActionNotification("Read authenticated GitHub profile")],
      ["get_team_members", fixedActionNotification("List GitHub team members")],
      ["get_teams", fixedActionNotification("List GitHub teams")],
      ["list_repository_collaborators", fixedActionNotification("List GitHub repository collaborators")],
      ["search_code", fixedActionNotification("Search GitHub code")],
      ["search_repositories", fixedActionNotification("Search GitHub repositories")],
      ["search_users", fixedActionNotification("Search GitHub users")],
      ["actions_get", fixedActionNotification("Read GitHub Actions data")],
      ["actions_list", fixedActionNotification("List GitHub Actions data")],
      ["actions_run_trigger", fixedActionNotification("Change GitHub workflow run")],
      ["get_job_logs", fixedActionNotification("Read GitHub Actions logs")],
      ["ui_get", fixedActionNotification("Read GitHub form options")],
      ["run_secret_scanning", fixedActionNotification("Scan for secrets with GitHub")],
    ]),
  ],
  [
    "contract:gmail",
    new Map([
      ["drafts_create", fixedActionNotification("Gmail: Draft email")],
      ["drafts_delete", fixedActionNotification("Delete Gmail draft")],
      ["drafts_get", fixedActionNotification("Read Gmail draft")],
      ["drafts_list", fixedActionNotification("Search Gmail drafts")],
      ["drafts_update", fixedActionNotification("Replace Gmail draft")],
      ["filters_create", fixedActionNotification("Create Gmail filter")],
      ["filters_delete", fixedActionNotification("Delete Gmail filter")],
      ["filters_get", fixedActionNotification("Read Gmail filter")],
      ["filters_list", fixedActionNotification("List Gmail filters")],
      ["labels_create", fixedActionNotification("Create Gmail label")],
      ["labels_delete", fixedActionNotification("Delete Gmail label")],
      ["labels_get", fixedActionNotification("Read Gmail label")],
      ["labels_list", fixedActionNotification("List Gmail labels")],
      ["labels_patch", fixedActionNotification("Update Gmail label")],
      ["messages_get", fixedActionNotification("Read Gmail message")],
      ["threads_get", fixedActionNotification("Read Gmail thread")],
      ["threads_list", fixedActionNotification("Gmail: Search threads")],
      ["threads_modify_labels", gmailThreadLabelsNotification],
    ]),
  ],
  ["environments", environmentNotificationFormatters],
  ["sessions", sessionNotificationFormatters],
  ["history", historyNotificationFormatters],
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
    "orchestration_v1",
    new Map([
      ["change_model", fixedActionNotification("Change Sandbox Session model")],
      ["change_reasoning_effort", fixedActionNotification("Change Sandbox Session reasoning effort")],
      ["create_session", fixedActionNotification("Create Session in Sandbox")],
      ["get_session", fixedActionNotification("Inspect Sandbox Session")],
      ["interrupt_turn", fixedActionNotification("Interrupt Sandbox Session turn")],
      ["launch_sandbox", fixedActionNotification("Launch Session Sandbox")],
      ["list_launch_presets", fixedActionNotification("List launch presets")],
      ["list_sessions", fixedActionNotification("List Sandbox Sessions")],
      ["read_turns", fixedActionNotification("Read Sandbox Session turns")],
      ["submit_input", fixedActionNotification("Submit Sandbox Session input")],
      ["wait_for_turn", fixedActionNotification("Wait for Sandbox Session turn")],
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
    "contract:tana",
    new Map([
      ["get_or_create_calendar_node", fixedActionNotification("Get or create calendar node")],
      ["move_node", tanaMoveNodeNotification],
      ...Array.from(tanaTitles, ([name, title]) => [name, fixedActionNotification(title)] as const),
    ]),
  ],
]);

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
