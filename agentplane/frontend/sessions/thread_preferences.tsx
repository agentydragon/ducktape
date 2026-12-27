import { createContext, useContext, useMemo, type JSX, type ReactNode } from "react";
import type { ThreadPreference, WatchThreadPreferencesResponse } from "../../app/api/app_service_pb";
import { appServiceClient } from "../transport/app_service_client";
import { followConnect } from "../transport/connect";
import { useStreamStatus, type StreamStatus } from "../transport/stream_status";
import { useWatchCollection, type CollectionWatchHandlers, type CollectionConfig } from "../transport/watch_collection";

const config: CollectionConfig<ThreadPreference, never> = { kind: "Thread preferences", key: (row) => row.threadId };
function follow(handlers: CollectionWatchHandlers<WatchThreadPreferencesResponse["frame"]>): () => void {
  return followConnect((options) => appServiceClient.watchThreadPreferences({}, options), {
    ...handlers,
    onFrame: ({ frame }) => handlers.onFrame(frame),
  });
}

interface PreferenceSnapshot {
  rows: ReadonlyMap<string, ThreadPreference> | null;
  current: boolean;
  status: StreamStatus | null;
}
const Preferences = createContext<PreferenceSnapshot>({ rows: null, current: false, status: null });

export function ThreadPreferencesProvider({ children }: { children: ReactNode }): JSX.Element {
  const { items, connection, current } = useWatchCollection(config, follow);
  const rows = useMemo(() => (items === null ? null : new Map(items.map((item) => [item.threadId, item]))), [items]);
  const status = useStreamStatus("Thread preferences", connection);
  const value = useMemo(() => ({ rows, current, status }), [rows, current, status]);
  return <Preferences.Provider value={value}>{children}</Preferences.Provider>;
}

export function useThreadPreferences(): PreferenceSnapshot {
  return useContext(Preferences);
}
