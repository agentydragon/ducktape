import type { ActionRequest } from "../../../action_service/api/action_service_pb";
import type { Volume } from "../../../controlplane/environments/api/environment_service_pb";

export interface ActionNotificationContent {
  title: string;
  text: string;
}

/** The notification-specific contribution; the service worker combines it with the caller title. */
export interface ActionNotificationParts {
  actionTitle: string;
  text: string;
}

/** The current records a notification names, looked up as the service worker shows it. Each lookup resolves to
 * `undefined` when the record or its name is unavailable. */
export interface RecordNames {
  identityName(uid: string): Promise<string | undefined>;
  environmentName(uid: string): Promise<string | undefined>;
  volume(uid: string): Promise<Volume | undefined>;
  storagePoolName(uid: string): Promise<string | undefined>;
  threadTitle(id: string): Promise<string | undefined>;
  sessionTitle(id: string): Promise<string | undefined>;
}

/** `previews` holds the Gmail subjects or Tana node names the operator opted into, by ID. */
export type ActionNotificationFormatter = (
  request: ActionRequest,
  previews: ReadonlyMap<string, string> | undefined,
  records: RecordNames
) => ActionNotificationParts | null | Promise<ActionNotificationParts | null>;

export type ActionReadDecision = { kind: "not-read" } | { kind: "invalid" } | { kind: "scoped"; scope: string };
