import { timestampFromDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { AppService } from "../../app_service_pb";
import type { RpcRoute } from "./connect_fetch";
import { rpcRoute } from "./fetch_mock";

const visualDrafts = new Map<string, Map<string, { revisionId: string; text: string; updatedAt: Timestamp }>>();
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
    return { accountKey: visualDraftAccount, drafts: [...(visualDrafts.get(input.threadId)?.values() ?? [])] };
  }),
  rpcRoute(AppService.method.writeThreadDraft, (input) => {
    requireOnline();
    const { revisionId, baseRevisionId, text } = input;
    const drafts = visualDrafts.get(input.threadId) ?? new Map();
    const separated = !!baseRevisionId && !drafts.delete(baseRevisionId);
    if (text) drafts.set(revisionId, { revisionId, text, updatedAt: timestampFromDate(new Date()) });
    visualDrafts.set(input.threadId, drafts);
    return { separated };
  }),
];
