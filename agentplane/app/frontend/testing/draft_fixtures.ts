import { timestampFromDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { AppService } from "../../app_service_pb";
import type { RpcRoute } from "./connect_fetch";
import { rpcRoute } from "./fetch_mock";

const visualDrafts = new Map<string, Map<string, { revisionId: string; text: string; updatedAt: Timestamp }>>();
const authoredDrafts = new Map<string, Map<string, { revisionId: string; text: string; updatedAt: Timestamp }>>();
const visualDraftAccount = "visual-draft-account";

function requireOnline(): void {
  if (!navigator.onLine) throw new ConnectError("Offline", Code.Unavailable);
}

export const draftRoutes: RpcRoute[] = [
  rpcRoute(AppService.method.listDraftThreads, () => ({
    accountKey: visualDraftAccount,
    threadIds: [...visualDrafts]
      .filter(([, drafts]) => [...drafts.values()].some((draft) => draft.text.trim()))
      .map(([id]) => id),
  })),
  rpcRoute(AppService.method.listThreadDrafts, (input) => {
    requireOnline();
    const collection = input.authoredThreadId ? authoredDrafts : visualDrafts;
    return {
      accountKey: visualDraftAccount,
      drafts: [...(collection.get(input.authoredThreadId || input.threadId)?.values() ?? [])],
    };
  }),
  rpcRoute(AppService.method.writeThreadDraft, (input) => {
    requireOnline();
    const { baseRevisionId, text } = input;
    const revisionId = input.sequence?.lastRevisionId ?? input.revisionId;
    const collection = input.authoredThreadId ? authoredDrafts : visualDrafts;
    const id = input.authoredThreadId || input.threadId;
    const drafts = collection.get(id) ?? new Map();
    const separated = !!baseRevisionId && !drafts.delete(baseRevisionId);
    if (text) drafts.set(revisionId, { revisionId, text, updatedAt: timestampFromDate(new Date()) });
    collection.set(id, drafts);
    return { separated };
  }),
];
