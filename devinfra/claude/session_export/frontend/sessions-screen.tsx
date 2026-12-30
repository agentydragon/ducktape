import type { JSX } from "react";

import { PageFrame } from "./page-frame";
import { useSyncStatus } from "./use-sync-status";
import { SessionViewer } from "./viewer";

export function SessionsScreen(): JSX.Element {
  const { status, error } = useSyncStatus();
  return (
    <PageFrame page="sessions" status={status} error={error}>
      <SessionViewer />
    </PageFrame>
  );
}
