import type {
  CommandNoticeAcknowledgement,
  CommandNoticeRevision,
  ListCommandNoticeAcknowledgementsResponse,
} from "../../../app/api/app_service_pb";
import { appServiceClient } from "../../transport/app_service_client";

const PAGE_SIZE = 25;
const MAX_BATCH = 100;

export async function acknowledgeCommandNotice(sessionId: string, notice: CommandNoticeRevision): Promise<void> {
  await appServiceClient.acknowledgeCommandNotice({ sessionId, notice });
}

export async function getCommandNoticeAcknowledgements(
  sessionId: string,
  notices: CommandNoticeRevision[],
  signal: AbortSignal
): Promise<CommandNoticeAcknowledgement[]> {
  const batches = [];
  for (let from = 0; from < notices.length; from += MAX_BATCH) {
    batches.push(
      appServiceClient
        .batchGetCommandNoticeAcknowledgements(
          { sessionId, notices: notices.slice(from, from + MAX_BATCH) },
          { signal }
        )
        .then(({ acknowledgements }) => acknowledgements)
    );
  }
  return (await Promise.all(batches)).flat();
}

export function listCommandNoticeAcknowledgements(
  sessionId: string,
  pageToken: string,
  signal: AbortSignal,
  executionFailures = false
): Promise<ListCommandNoticeAcknowledgementsResponse> {
  return appServiceClient.listCommandNoticeAcknowledgements(
    { sessionId, pageSize: PAGE_SIZE, pageToken, executionFailures },
    { signal }
  );
}
