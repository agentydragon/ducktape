import { Operation } from "../../../proto/command_pb";
import { MAX_DISPATCH_BATCH } from "../dispatcher_client";
import { readDispatchReceipts } from "./dispatch_workset";
import type { LocalCommandSnapshot } from "./local_commands";

import type { DraftReceiptReader } from "../../composer/drafts";

export const readDraftReceipts: DraftReceiptReader = async function* (sessionId, candidates) {
  for (let offset = 0; offset < candidates.length; offset += MAX_DISPATCH_BATCH) {
    const batch = candidates.slice(offset, offset + MAX_DISPATCH_BATCH);
    const rows = await readDispatchReceipts(
      sessionId,
      batch.map((draft) => draft.revisionId),
      new AbortController().signal
    );
    for (const [index, { result }] of rows.entries()) {
      if (result.case !== "dispatch") continue;
      const receipt = result.value;
      const command = receipt.command;
      const draft = batch[index];
      if (
        receipt.operation === Operation.SUBMIT_INPUT &&
        command?.commandId === draft.revisionId &&
        command.operation.case === "submitInput" &&
        command.operation.value.text === draft.text
      ) {
        yield draft.revisionId;
      }
    }
  }
};

export function submittedDrafts(local: LocalCommandSnapshot): string[] {
  return local.commands
    .filter(({ command }) => command.operation.case === "submitInput")
    .map(({ command }) => command.commandId);
}
