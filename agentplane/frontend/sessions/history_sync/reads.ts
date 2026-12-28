/** History's reads for a Session window, through the app's History facade. */
import { followConnect } from "../../transport/connect";
import { historyServiceClient } from "../../transport/history_service_client";
import { LISTED_TURNS, type HistoryReads } from "./window";

export const historyReads: HistoryReads = {
  async listSessionTurns(sessionId, signal) {
    let cacheAccount: string | null = null;
    const listing = await historyServiceClient.listSessionTurns(
      { sessionId, limit: LISTED_TURNS },
      {
        signal,
        onHeader: (headers) => {
          cacheAccount = headers.get("Agentplane-Cache-Account");
        },
      }
    );
    return { listing, cacheAccount };
  },
  readSessionEvents: (request, signal) => historyServiceClient.readSessionEvents(request, { signal }),
  readEventBodies: (request, signal) => historyServiceClient.readEventBodies(request, { signal }),
  followSession: (request, handlers) =>
    followConnect((options) => historyServiceClient.followSession(request(), options), handlers),
};
