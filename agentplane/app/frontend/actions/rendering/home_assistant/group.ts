import { homeAssistantOrganizationRenderers } from "./organization";
import { homeAssistantOperationsRenderers } from "./operations";
import { homeAssistantHistoryRenderers } from "./history";
import type { ActionPresentation } from "../presentation";
import { homeAssistantRenderers } from "../home_assistant";

const homeAssistantGroup: ReadonlyMap<string, ActionPresentation> = new Map([
  ...homeAssistantRenderers,
  ...homeAssistantHistoryRenderers,
  ...homeAssistantOrganizationRenderers,
  ...homeAssistantOperationsRenderers,
]);

export const homeAssistantPresentationGroup: readonly [string, typeof homeAssistantGroup] = [
  "home_assistant",
  homeAssistantGroup,
];
