import { timestampFromDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { AppService, type DraftAttachment } from "../../app/api/app_service_pb";
import type { RpcRoute } from "./connect_fetch";
import { rpcWatch } from "./network";
import { rpcRoute } from "./fetch_mock";

const visualDrafts = new Map<string, Map<string, { revisionId: string; text: string; updatedAt: Timestamp }>>();
const authoredDrafts = new Map<string, Map<string, { revisionId: string; text: string; updatedAt: Timestamp }>>();
const visualDraftAccount = "visual-draft-account";

function requireOnline(): void {
  if (!navigator.onLine) throw new ConnectError("Offline", Code.Unavailable);
}

function draftTarget(attachment: DraftAttachment | undefined) {
  const target = attachment?.target;
  if (!target?.case) throw new ConnectError("Missing draft attachment", Code.InvalidArgument);
  return { collection: target.case === "authoredThreadId" ? authoredDrafts : visualDrafts, id: target.value };
}

export const draftRoutes: RpcRoute[] = [
  rpcRoute(AppService.method.watchDraftChanges, (_, signal) => rpcWatch([{}], signal)),
  rpcRoute(AppService.method.listDraftPresence, () => ({
    accountKey: visualDraftAccount,
    sessionIds: [...visualDrafts]
      .filter(([, drafts]) => [...drafts.values()].some((draft) => draft.text.trim()))
      .map(([id]) => id),
    authoredThreadIds: [...authoredDrafts]
      .filter(([, drafts]) => [...drafts.values()].some((draft) => draft.text.trim()))
      .map(([id]) => id),
  })),
  rpcRoute(AppService.method.listThreadDrafts, (input) => {
    requireOnline();
    const { collection, id } = draftTarget(input.attachment);
    return {
      accountKey: visualDraftAccount,
      drafts: [...(collection.get(id)?.values() ?? [])],
    };
  }),
  rpcRoute(AppService.method.writeThreadDraft, (input) => {
    requireOnline();
    const { baseRevisionId, text } = input;
    const revisionId = input.sequence?.lastRevisionId ?? input.revisionId;
    const { collection, id } = draftTarget(input.attachment);
    const drafts = collection.get(id) ?? new Map();
    const separated = !!baseRevisionId && !drafts.delete(baseRevisionId);
    if (text) drafts.set(revisionId, { revisionId, text, updatedAt: timestampFromDate(new Date()) });
    collection.set(id, drafts);
    return { separated };
  }),
];
