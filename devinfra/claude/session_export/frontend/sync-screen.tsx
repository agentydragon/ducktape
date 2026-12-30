import { useCallback, useEffect, useState, type JSX } from "react";
import { Stack, Text } from "@mantine/core";

import { syncNow } from "./api";
import { Overview } from "./overview";
import { PageFrame } from "./page-frame";
import { Pairing } from "./pairing";
import { useSyncStatus } from "./use-sync-status";

/** Relative times move between polls, so tick them like a clock. */
const TICK_MS = 1_000;

export function SyncScreen(): JSX.Element {
  const { status, error, setStatus, setError, refresh } = useSyncStatus();
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    const tick = globalThis.setInterval(() => setNow(Date.now()), TICK_MS);
    return () => globalThis.clearInterval(tick);
  }, []);

  const requestSync = useCallback(async (): Promise<void> => {
    try {
      await syncNow();
      await refresh();
    } catch (reason) {
      setError({
        title: "Sync could not start",
        message: reason instanceof Error ? reason.message : "Could not start a sync.",
      });
    }
  }, [refresh, setError]);

  return (
    <PageFrame page="sync" status={status} error={error}>
      <Stack gap="md">
        {status === null ? (
          <Text>Loading…</Text>
        ) : (
          <>
            <Overview status={status} now={now} onSyncNow={() => void requestSync()} />
            <Pairing paired={status.credential !== null} onPaired={setStatus} />
          </>
        )}
      </Stack>
    </PageFrame>
  );
}
