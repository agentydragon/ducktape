import { environments } from "../transport/environments_client";
import type { EnvironmentRef } from "./client";
import { ResourceWarningsProvider } from "./resources";
import { createContext, type JSX, type ReactNode, useContext, useMemo } from "react";
import {
  type EnvironmentChunk,
  type EnvironmentDescriptor,
  type EnvironmentRemoval,
  type Volume,
  type VolumeChunk,
  type VolumeRemoval,
} from "../../../controlplane/environments/v1/environment_service_pb";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../transport/watch_collection";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";
import { followConnect } from "../transport/connect";
import { type StreamConnection } from "../transport/stream_reader";
import { useStreamStatus } from "../transport/stream_status";

import { type Live } from "../transport/live";

type EnvironmentFrame = CollectionFrame<EnvironmentDescriptor, EnvironmentChunk, EnvironmentRemoval>;

// Keyed by UID: the server removes a replaced incarnation before it sends the same-name successor.
const ENVIRONMENTS: CollectionConfig<EnvironmentDescriptor, EnvironmentRemoval> = {
  kind: "Environment inventory",
  key: (sandbox) => (sandbox.uid && sandbox.name ? sandbox.uid : undefined),
  removal: { key: ({ uid }) => uid },
};

const environmentItems = (chunk: EnvironmentChunk): readonly EnvironmentDescriptor[] => chunk.environments;

const SandboxesLiveContext = createContext<Live<EnvironmentDescriptor[]> | null>(null);

function followInventory(handlers: CollectionWatchHandlers<EnvironmentFrame>): () => void {
  return followConnect((options) => environments.watchEnvironments({}, options), {
    ...handlers,
    onFrame: ({ frame }) => handlers.onFrame(frame),
  });
}

/** One caller-scoped EnvironmentService stream shared by all inventory consumers. */
export function SandboxesLiveProvider({ children }: { children: ReactNode }): JSX.Element {
  const { items, connection, current: ready } = useWatchCollection(ENVIRONMENTS, followInventory, environmentItems);
  const snapshot = useMemo(
    () => (items === null ? null : [...items].sort((a, b) => a.name.localeCompare(b.name))),
    [items]
  );
  const stalled = !ready
    ? connection.phase === "reconnecting"
      ? (connection.lastError ?? "Inventory watch disconnected")
      : "Waiting for inventory snapshot"
    : null;
  const stream = useStreamStatus("Sandboxes", connection, stalled);
  const live: Live<EnvironmentDescriptor[]> = {
    snapshot,
    health: snapshot === null ? null : { healthy: ready, failing: {} },
    stream,
  };
  return (
    <SandboxesLiveContext.Provider value={live}>
      <ResourceWarningsProvider targets={snapshot ?? []}>{children}</ResourceWarningsProvider>
    </SandboxesLiveContext.Provider>
  );
}

/** Whether the inventory stream is current and the server's watch behind it healthy, so its Sandboxes are live. */
export function sandboxInventoryFresh(live: Live<EnvironmentDescriptor[]>): boolean {
  return live.stream.standing === "current" && live.health?.healthy === true;
}

export function useRequiredSandboxesLive(): Live<EnvironmentDescriptor[]> {
  const live = useContext(SandboxesLiveContext);
  if (!live) throw new Error("Sandbox status requires SandboxesLiveProvider");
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
  const stream = useStreamStatus(
    "Environment",
    identity === null ? DISABLED_ENVIRONMENT_CONNECTION : connection,
    identity !== null && environment === null ? "Waiting for environment snapshot" : null
  );
  return { environment, stream };
}

const VOLUMES: CollectionConfig<Volume, VolumeRemoval> = {
  kind: "Volume inventory",
  key: (volume) => volume.request?.uid,
  removal: { key: ({ uid }) => uid },
};

const volumeItems = (chunk: VolumeChunk): readonly Volume[] => chunk.volumes;

function followVolumes(
  handlers: CollectionWatchHandlers<CollectionFrame<Volume, VolumeChunk, VolumeRemoval>>
): () => void {
  return followConnect((options) => environments.watchVolumes({}, options), {
    ...handlers,
    onFrame: ({ frame }) => handlers.onFrame(frame),
  });
}

export function useVolumeInventory(): { items: Volume[] | null; current: boolean } {
  const { items, current, connection } = useWatchCollection(VOLUMES, followVolumes, volumeItems);
  useStreamStatus("Volumes", connection, current ? null : "Waiting for volume snapshot");
  return { items, current };
}
