import {
  type MailboxSubscription,
  type Session,
  SessionStatus_Admission as Admission,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { attachedID, deliveryStopped } from "../thread_sessions/attachments";

export interface ThreadAttachmentSelection {
  current: Session[];
  messenger: Session[];
  indicator: "sessions" | "archived" | "inactive" | "unlinked";
  confirmClose: boolean;
}

export function selectThreadAttachments(
  id: string,
  uid: string | undefined,
  candidates: readonly Session[],
  subscriptions: ReadonlyMap<string, readonly MailboxSubscription[]>,
  now: number
): ThreadAttachmentSelection {
  const current: Session[] = [];
  const inactive: Session[] = [];
  const previous: Session[] = [];
  for (const session of candidates) {
    if (!uid || session.identity?.uid !== uid) continue;
    let linked = false;
    let active = false;
    let stoppedAfterAcceptance = false;
    for (const sub of subscriptions.get(session.sessionId) ?? []) {
      if (attachedID(sub) !== id) continue;
      linked = true;
      if (deliveryStopped(sub, now)) {
        stoppedAfterAcceptance ||= sub.accepted === true;
      } else {
        active ||= sub.accepted !== false;
      }
    }
    if (!linked) continue;
    (active ? current : inactive).push(session);
    if (stoppedAfterAcceptance) previous.push(session);
  }

  // A sole inactive Session still provides a delivery explanation in the messenger.
  const messenger = !current.length && inactive.length === 1 ? inactive : current;
  let indicator: ThreadAttachmentSelection["indicator"] = "unlinked";
  if (current.length) indicator = "sessions";
  else if (previous.length) indicator = previous.every((session) => session.status?.archived) ? "archived" : "inactive";
  const confirmClose = current.some((session) => session.status?.admission !== Admission.CLOSED);
  return { current, messenger, indicator, confirmClose };
}
