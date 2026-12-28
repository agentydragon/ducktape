import { create } from "@bufbuild/protobuf";
import { useEffect, useEffectEvent, useState } from "react";

import { CommandNoticeRevisionSchema, type CommandNoticeRevision } from "../../../app/api/app_service_pb";
import {
  DeliveryState,
  type DispatchWorksetItem,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { Operation } from "../../../proto/command_pb";
import { displayableError } from "../../transport/client";
import { acknowledgeCommandNotice, getCommandNoticeAcknowledgements } from "./command_notice_client";
import type { LocalCommand } from "./local_commands";
import { SessionViewCommandOutcome, type SessionViewEntity } from "../../../history_service/api/history_service_pb";

/** Read immediately and on return to the tab. Superseded reads must ignore late results. */
export function refreshNoticeReads(read: (signal: AbortSignal) => void): () => void {
  let request = new AbortController();
  read(request.signal);
  const refresh = () => {
    if (document.visibilityState !== "visible") return;
    request.abort();
    request = new AbortController();
    read(request.signal);
  };
  document.addEventListener("visibilitychange", refresh);
  return () => {
    document.removeEventListener("visibilitychange", refresh);
    request.abort();
  };
}

type Revision = Pick<CommandNoticeRevision, "commandId" | "receiptVersion" | "outcomeCursor">;

export function noticeKey(notice: Revision): string {
  return notice.outcomeCursor !== undefined
    ? JSON.stringify([notice.commandId, "execution", notice.outcomeCursor.toString()])
    : JSON.stringify([notice.commandId, notice.receiptVersion?.toString()]);
}

export function executionNotice(row: SessionViewEntity): CommandNoticeRevision | undefined {
  if (row.entity.case !== "command") return;
  const { operation, outcome } = row.entity.value;
  if (
    outcome !== SessionViewCommandOutcome.FAILED &&
    !(operation === Operation.SUBMIT_INPUT && outcome === SessionViewCommandOutcome.NOOP)
  )
    return;
  const cursor = row.entity.value.outcomeCursor;
  if (cursor === undefined || cursor <= 0n) return;
  return create(CommandNoticeRevisionSchema, { commandId: row.entityId, outcomeCursor: cursor });
}

export function isDeliveryIssue(state: DeliveryState): boolean {
  return state === DeliveryState.FAILED || state === DeliveryState.UNKNOWN;
}

export function matchingLocalIssue(
  command: LocalCommand,
  sessionId: string,
  issues: readonly DispatchWorksetItem[]
): DispatchWorksetItem | undefined {
  const receipt = command.dispatch;
  if (command.admission || receipt === null || receipt.sessionId !== sessionId) return;
  // Compare the local display to the latest visible server notice. A different update, outcome,
  // or diagnostic keeps the local row visible. The revision sent to App always comes from Dispatcher.
  return issues.find(
    (issue) =>
      issue.commandId === receipt.commandId &&
      issue.state === receipt.state &&
      issue.operation === receipt.operation &&
      (receipt.receiptVersion !== undefined && receipt.receiptVersion > 0n
        ? receipt.receiptVersion === issue.receiptVersion
        : receipt.updatedAt !== undefined &&
          issue.updatedAt?.seconds === receipt.updatedAt.seconds &&
          issue.updatedAt?.nanos === receipt.updatedAt.nanos) &&
      (issue.reasonTruncated
        ? issue.reason !== undefined && receipt.reason?.startsWith(issue.reason)
        : receipt.reason === issue.reason)
  );
}

export interface NoticeAttention {
  issues: readonly DispatchWorksetItem[];
  acknowledged: (item: Revision) => boolean;
  canAcknowledge: (item: DispatchWorksetItem) => boolean;
  /** Records `item` as seen; rejects with a displayable failure. Track it with `DismissNotice`. */
  acknowledge: (item: DispatchWorksetItem) => Promise<void>;
  historyRevision: number;
  /** The acknowledgement lookup's failure, or the selected receipt's. A dismissal's failure shows at its button. */
  error: string | null;
}

export const NO_ISSUES: readonly DispatchWorksetItem[] = [];

export function useCommandNoticeAttention(
  sessionId: string,
  issues: readonly DispatchWorksetItem[],
  stale: boolean,
  archiveIssues: readonly DispatchWorksetItem[],
  selectedError: string | null
): NoticeAttention {
  const eligible = [...(stale ? NO_ISSUES : issues), ...archiveIssues]
    .filter((item) => isDeliveryIssue(item.state) && (item.receiptVersion ?? 0n) > 0n)
    .map(({ commandId, receiptVersion }) => create(CommandNoticeRevisionSchema, { commandId, receiptVersion }));
  const acknowledgements = useNoticeAcknowledgements(sessionId, eligible, "Could not acknowledge the delivery issue.");
  return {
    issues,
    acknowledged: acknowledgements.acknowledged,
    canAcknowledge: (item) => isDeliveryIssue(item.state) && acknowledgements.eligible(item),
    acknowledge: acknowledgements.acknowledge,
    historyRevision: acknowledgements.historyRevision,
    error: acknowledgements.error ?? selectedError,
  };
}

export interface NoticeAcknowledgements {
  acknowledged: (notice: Revision) => boolean;
  eligible: (notice: Revision) => boolean;
  historyRevision: number;
  /** The acknowledgement lookup's failure. */
  error: string | null;
  /** Records `notice` as seen; rejects with a displayable failure. Track it with `DismissNotice`. */
  acknowledge: (notice: Revision) => Promise<void>;
}

export function useNoticeAcknowledgements(
  sessionId: string,
  notices: readonly CommandNoticeRevision[],
  writeFailure = "Could not dismiss the command outcome."
): NoticeAcknowledgements {
  // The workset and archive can describe the same revision. Only changes to the
  // set of keys restart the lookup. Use the original protobufs for reads and writes.
  const eligible = new Map(notices.map((notice) => [noticeKey(notice), notice] as const));
  const revisions = JSON.stringify([...eligible.keys()].sort());
  const currentSelection = useEffectEvent(() => eligible);
  const [acknowledged, setAcknowledged] = useState<ReadonlySet<string>>(() => new Set());
  const [lookupError, setLookupError] = useState<string | null>(null);
  const [historyRevision, setHistoryRevision] = useState(0);

  useEffect(() => {
    const selection = currentSelection();
    if (!selection.size) {
      setLookupError(null);
      return;
    }
    const batch = [...selection.values()];
    return refreshNoticeReads((signal) => {
      getCommandNoticeAcknowledgements(sessionId, batch, signal)
        .then((acknowledgements) => {
          if (signal.aborted) return;
          setAcknowledged((previous) => {
            // Recorded acknowledgements are additive. A lookup started before a successful
            // mutation can return a page that does not yet include it.
            const matches = new Set([...previous].filter((key) => selection.has(key)));
            for (const { notice } of acknowledgements) {
              if (!notice) continue;
              const key = noticeKey(notice);
              if (selection.has(key)) matches.add(key);
            }
            return matches;
          });
          setLookupError(null);
        })
        .catch((error: unknown) => {
          if (signal.aborted) return;
          setLookupError(`Could not load acknowledgements. ${displayableError(error)}`);
        });
    });
  }, [sessionId, revisions]);

  return {
    acknowledged: (notice) => acknowledged.has(noticeKey(notice)),
    eligible: (notice) => eligible.has(noticeKey(notice)),
    historyRevision,
    error: lookupError,
    acknowledge: async (revision) => {
      const key = noticeKey(revision);
      const notice = eligible.get(key);
      if (!notice || acknowledged.has(key)) return;
      try {
        await acknowledgeCommandNotice(sessionId, notice);
      } catch (error) {
        throw new Error(`${writeFailure} ${displayableError(error)}`, { cause: error });
      }
      setAcknowledged((previous) => new Set([...previous, key]));
      setHistoryRevision((revision) => revision + 1);
    },
  };
}
