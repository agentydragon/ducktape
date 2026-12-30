import { useCallback, useEffect, useState } from "react";

import { getStatus } from "./api";
import type { SyncStatus } from "./schema";

/** A cycle moves the counts, and pairing or "Poll now" should show up without a reload. */
const POLL_INTERVAL_MS = 5_000;

export type StatusError = { title: string; message: string };
export type SyncStatusState = {
  status: SyncStatus | null;
  error: StatusError | null;
  setStatus: (status: SyncStatus) => void;
  setError: (error: StatusError | null) => void;
  refresh: () => Promise<void>;
};

export function useSyncStatus(): SyncStatusState {
  const [status, setStatus] = useState<SyncStatus | null>(null);
  const [error, setError] = useState<StatusError | null>(null);
  const refresh = useCallback(async (): Promise<void> => {
    try {
      setStatus(await getStatus());
      setError(null);
    } catch (reason) {
      setError({
        title: "Sync status unavailable",
        message: reason instanceof Error ? reason.message : "Could not load the status.",
      });
    }
  }, []);

  useEffect(() => {
    void refresh();
    const poll = globalThis.setInterval(() => void refresh(), POLL_INTERVAL_MS);
    return () => globalThis.clearInterval(poll);
  }, [refresh]);

  return { status, error, setStatus, setError, refresh };
}
