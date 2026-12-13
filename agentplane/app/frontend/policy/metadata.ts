/** PolicyBinding label that pins ownership to one Identity incarnation. */
export const IDENTITY_UID_LABEL = "agentplane.allegedly.works/identity-uid";

/** Rule types whose per-rule egress resolution is shown in PolicySet details. */
export function hasVisibleEgressResolution(ruleType: string): boolean {
  return ruleType === "egress" || ruleType === "postgres";
}
