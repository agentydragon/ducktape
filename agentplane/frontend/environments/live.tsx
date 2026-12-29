import { environments } from "../transport/environments_client";
import type { EnvironmentRef } from "./client";
import { ResourceWarningsProvider } from "./resources";
import { createContext, type JSX, type ReactNode, useContext, useMemo } from "react";
import {
  type EnvironmentDescriptor,
  type EnvironmentRemoval,
  type Volume,
  type VolumeRemoval,
} from "../../controlplane/environments/api/environment_service_pb";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../transport/watch_collection";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";
import { followConnect } from "../transport/connect";
import { type StreamConnection } from "../transport/stream_reader";
import { type StreamStatus, useOptionalStreamStatus, useStreamStatus } from "../transport/stream_status";

import { type Live } from "../transport/live";

type EnvironmentFrame = CollectionFrame<EnvironmentDescriptor, EnvironmentRemoval>;

// Keyed by UID: the server removes a replaced incarnation before it sends the same-name successor.
const ENVIRONMENTS: CollectionConfig<EnvironmentDescriptor, EnvironmentRemoval> = {
  kind: "Environment inventory",
  key: (environment) => (environment.uid && environment.name ? environment.uid : undefined),
  removal: { key: ({ uid }) => uid },
};

const EnvironmentsLiveContext = createContext<Live<EnvironmentDescriptor[]> | null>(null);

function followInventory(handlers: CollectionWatchHandlers<EnvironmentFrame>): () => void {
  return followConnect((options) => environments.watchEnvironments({}, options), {
    ...handlers,
    onFrame: ({ frame }) => handlers.onFrame(frame),
  });
}

/** One caller-scoped EnvironmentService stream shared by all inventory consumers. */
export function EnvironmentsLiveProvider({ children }: { children: ReactNode }): JSX.Element {
  const { items, connection, current: ready } = useWatchCollection(ENVIRONMENTS, followInventory);
  const snapshot = useMemo(
    () => (items === null ? null : [...items].sort((a, b) => a.name.localeCompare(b.name))),
    [items]
  );
  const stream = useStreamStatus("Environments", connection);
  const live: Live<EnvironmentDescriptor[]> = {
    snapshot,
    health: snapshot === null ? null : { healthy: ready, failing: {} },
    stream,
  };
  return (
    <EnvironmentsLiveContext.Provider value={live}>
      <ResourceWarningsProvider targets={snapshot ?? []}>{children}</ResourceWarningsProvider>
    </EnvironmentsLiveContext.Provider>
  );
}

/** Whether the inventory stream is current and the server's watch behind it healthy, so its Environments are live. */
export function environmentInventoryFresh(live: Live<EnvironmentDescriptor[]>): boolean {
  return live.stream.standing === "current" && live.health?.healthy === true;
}

/** The shared inventory when `EnvironmentsLiveProvider` is mounted, else null (e.g. an Action card gallery). */
export function useOptionalEnvironmentsLive(): Live<EnvironmentDescriptor[]> | null {
  return useContext(EnvironmentsLiveContext);
}

export function useRequiredEnvironmentsLive(): Live<EnvironmentDescriptor[]> {
  const live = useContext(EnvironmentsLiveContext);
  if (!live) throw new Error("Environment status requires EnvironmentsLiveProvider");
  return live;
}

const DISABLED_ENVIRONMENT_CONNECTION: StreamConnection = { phase: "live", since: 0 };

/** Exact-target observation; a reconnect begins a fresh generated EnvironmentService snapshot. */
export function useEnvironmentWatch(target: EnvironmentRef | undefined): {
  environment: EnvironmentDescriptor | null;
  stream: ReturnType<typeof useStreamStatus>;
} {
  const name = target?.name;
  const uid = target?.uid;
  const identity = name && uid ? `${name}\0${uid}` : null;
  const follow = useMemo(() => {
    if (identity === null) return null;
    return (handlers: ValueWatchHandlers<EnvironmentDescriptor>) =>
      followConnect((options) => environments.watchEnvironment({ environmentUid: uid! }, options), {
        onOpen: handlers.onOpen,
        onFrame: ({ environment }) => {
          if (!environment || environment.name !== name || environment.uid !== uid)
            throw new Error("EnvironmentService returned a different target");
          handlers.onValue(environment);
        },
        onConnection: handlers.onConnection,
      });
  }, [identity, name, uid]);
  const { value: environment, connection } = useWatchValue(follow, false, identity);
  const stream = useStreamStatus("Environment", identity === null ? DISABLED_ENVIRONMENT_CONNECTION : connection);
  return { environment, stream };
}

const VOLUMES: CollectionConfig<Volume, VolumeRemoval> = {
  kind: "Volume inventory",
  key: (volume) => volume.uid,
  removal: { key: ({ uid }) => uid },
};

function followVolumes(handlers: CollectionWatchHandlers<CollectionFrame<Volume, VolumeRemoval>>): () => void {
  return followConnect((options) => environments.watchVolumes({}, options), {
    ...handlers,
    onFrame: ({ frame }) => handlers.onFrame(frame),
  });
}

export function useVolumeInventory(): { items: Volume[] | null; current: boolean; status: StreamStatus } {
  const { items, current, connection } = useWatchCollection(VOLUMES, followVolumes);
  return { items, current, status: useStreamStatus("Volumes", connection) };
}

/** `useVolumeInventory` only while `watching`: otherwise no watch, and no stream for the topbar to report. */
export function useVolumeInventoryWhile(watching: boolean): { volumes: Volume[] | null; status: StreamStatus | null } {
  const { items, connection } = useWatchCollection(VOLUMES, watching ? followVolumes : null);
  return { volumes: items, status: useOptionalStreamStatus("Volumes", watching ? connection : null) };
}
