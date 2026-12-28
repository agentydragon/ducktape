import type {
  CommandNoticeAcknowledgement,
  CommandNoticeRevision,
  ListCommandNoticeAcknowledgementsResponse,
} from "../../../app/api/app_service_pb";
import { appServiceClient } from "../../transport/app_service_client";

const PAGE_SIZE = 25;
const MAX_BATCH = 100;

export async function acknowledgeCommandNotice(threadId: string, notice: CommandNoticeRevision): Promise<void> {
  await appServiceClient.acknowledgeCommandNotice({ threadId, notice });
}

export async function getCommandNoticeAcknowledgements(
  threadId: string,
  notices: CommandNoticeRevision[],
  signal: AbortSignal
): Promise<CommandNoticeAcknowledgement[]> {
  const batches = [];
  for (let from = 0; from < notices.length; from += MAX_BATCH) {
    batches.push(
      appServiceClient
        .batchGetCommandNoticeAcknowledgements({ threadId, notices: notices.slice(from, from + MAX_BATCH) }, { signal })
        .then(({ acknowledgements }) => acknowledgements)
    );
  }
  return (await Promise.all(batches)).flat();
}

export function listCommandNoticeAcknowledgements(
  threadId: string,
  pageToken: string,
  signal: AbortSignal,
  executionFailures = false
): Promise<ListCommandNoticeAcknowledgementsResponse> {
  return appServiceClient.listCommandNoticeAcknowledgements(
    { threadId, pageSize: PAGE_SIZE, pageToken, executionFailures },
    { signal }
  );
}
