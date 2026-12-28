import { createContext, useContext, useMemo, type JSX, type ReactNode } from "react";
import type { OperatorThreadState, WatchOperatorThreadStatesResponse } from "../../app/api/app_service_pb";
import { appServiceClient } from "../transport/app_service_client";
import { followConnect } from "../transport/connect";
import { useStreamStatus, type StreamStatus } from "../transport/stream_status";
import { useWatchCollection, type CollectionWatchHandlers, type CollectionConfig } from "../transport/watch_collection";

const config: CollectionConfig<OperatorThreadState, never> = {
  kind: "Operator thread state",
  key: (row) => row.threadId,
};
function follow(handlers: CollectionWatchHandlers<WatchOperatorThreadStatesResponse["frame"]>): () => void {
  return followConnect((options) => appServiceClient.watchOperatorThreadStates({}, options), {
    ...handlers,
    onFrame: ({ frame }) => handlers.onFrame(frame),
  });
}

interface OperatorThreadStateSnapshot {
  rows: ReadonlyMap<string, OperatorThreadState> | null;
  current: boolean;
  status: StreamStatus | null;
}
const OperatorThreadStatesContext = createContext<OperatorThreadStateSnapshot>({
  rows: null,
  current: false,
  status: null,
});

export function OperatorThreadStatesProvider({ children }: { children: ReactNode }): JSX.Element {
  const { items, connection, current } = useWatchCollection(config, follow);
  const rows = useMemo(() => (items === null ? null : new Map(items.map((item) => [item.threadId, item]))), [items]);
  const status = useStreamStatus("Operator thread state", connection);
  const value = useMemo(() => ({ rows, current, status }), [rows, current, status]);
  return <OperatorThreadStatesContext.Provider value={value}>{children}</OperatorThreadStatesContext.Provider>;
}

export function useOperatorThreadStates(): OperatorThreadStateSnapshot {
  return useContext(OperatorThreadStatesContext);
}
