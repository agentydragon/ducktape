// React presentation registry for Actions. Each Action can choose a human-facing label, a different
// widget for the collapsed and opened Actions pane, and full-detail arguments and results. The parallel,
// React-free notification registry lives in ../notifications because the service worker imports it.
// Contract-backed entries use the contract: namespace, reflected RPCs their service path, other Actions group keys.
// Unknown identities, contracts or payloads fall back to the host's generic view.
import { ActionRendering, type ActionRegistry } from "./dispatch";
import { actionAuditPresentationGroup } from "./audit_reads";
import { egressAdminPresentationGroup, egressRulesPresentationGroup } from "./egress";
import { kubernetesAdminPresentationGroup } from "./kubernetes_admin/index";
import { githubPresentationGroup } from "./github/index";
import { homeAssistantPresentationGroup } from "./home_assistant/group";
import { gmailPresentationGroup } from "./gmail";
import { googleCalendarPresentationGroup } from "./google_calendar";
import { grocyPresentationGroup } from "./grocy";
import { tanaPresentationGroup } from "./tana";
import { environmentsPresentationGroup } from "./environments";
import { historyPresentationGroup } from "./history";
import { historyWaitPresentationGroup } from "./history_wait";
import { policyPresentationGroup } from "./policy";
import { sessionsPresentationGroup } from "./sessions";
import { sshPresentationGroup } from "./ssh/index";
import { threadsPresentationGroup } from "./threads";

// Maps avoid prototype-key lookups for group and Action names.
export const ACTION_RENDERERS: ActionRegistry = new Map([
  actionAuditPresentationGroup,
  egressAdminPresentationGroup,
  egressRulesPresentationGroup,
  kubernetesAdminPresentationGroup,
  githubPresentationGroup,
  gmailPresentationGroup,
  googleCalendarPresentationGroup,
  homeAssistantPresentationGroup,
  grocyPresentationGroup,
  tanaPresentationGroup,
  environmentsPresentationGroup,
  sessionsPresentationGroup,
  policyPresentationGroup,
  historyPresentationGroup,
  historyWaitPresentationGroup,
  sshPresentationGroup,
  threadsPresentationGroup,
]);

export const appActionRendering: ActionRendering = new ActionRendering(ACTION_RENDERERS);
