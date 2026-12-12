import { ResourceWarningsProvider } from "./resources";
import { fromJson } from "@bufbuild/protobuf";
import { createContext, type JSX, type ReactNode, useContext, useMemo, useState } from "react";
import { type EnvironmentTarget } from "../../../proto/identity_pb";
import {
  WatchEnvironmentsResponseSchema,
  WatchEnvironmentResponseSchema,
  type EnvironmentChunk,
  type EnvironmentDescriptor,
} from "../../../environments/v1/environment_service_pb";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../transport/watch_collection";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";
import { followWatch } from "../transport/watch_stream";
import { type StreamConnection } from "../transport/stream_reader";
import { useStreamStatus } from "../transport/stream_status";

import { type Live } from "../transport/live";

export function liveSandboxesUrl(): string {
  return "/upstream/environments/v1/environments:watch";
}

type EnvironmentFrame = CollectionFrame<EnvironmentDescriptor, EnvironmentChunk, EnvironmentTarget>;

function targetKey(target: EnvironmentTarget | undefined): string | undefined {
  return target?.uid && target.namespace && target.name ? `${target.namespace}\0${target.name}` : undefined;
}

const ENVIRONMENTS: CollectionConfig<EnvironmentDescriptor, EnvironmentTarget> = {
  kind: "Environment inventory",
  key: (sandbox) => targetKey(sandbox.target),
  removal: { key: targetKey, matches: (held, target) => held.target?.uid === target.uid },
};

const environmentItems = (chunk: EnvironmentChunk): readonly EnvironmentDescriptor[] => chunk.environments;

const SandboxesLiveContext = createContext<Live<EnvironmentDescriptor[]> | null>(null);

/** One caller-scoped EnvironmentService stream shared by all inventory consumers. */
export function SandboxesLiveProvider({ children }: { children: ReactNode }): JSX.Element {
  const [ready, setReady] = useState(false);
  const follow = useMemo(
    () => (handlers: CollectionWatchHandlers<EnvironmentFrame>) =>
      followWatch(liveSandboxesUrl(), {
        ...handlers,
        onOpen: () => {
          setReady(false);
          handlers.onOpen();
        },
        onFrame: (result) => {
          const { frame } = fromJson(WatchEnvironmentsResponseSchema, result);
          handlers.onFrame(frame);
          if (frame.case === "snapshotComplete") setReady(true);
        },
        onConnection: (next) => {
          if (next.phase !== "live") setReady(false);
          handlers.onConnection(next);
        },
      }),
    []
  );
  const { items, connection } = useWatchCollection(ENVIRONMENTS, follow, environmentItems);
  const snapshot = useMemo(
    () =>
      items === null
        ? null
        : [...items].sort(
            (a, b) =>
              a.target!.namespace.localeCompare(b.target!.namespace) || a.target!.name.localeCompare(b.target!.name)
          ),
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
      <ResourceWarningsProvider targets={snapshot?.flatMap(({ target }) => (target ? [target] : [])) ?? []}>
        {children}
      </ResourceWarningsProvider>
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
export function useEnvironmentWatch(target: EnvironmentTarget | undefined): {
  environment: EnvironmentDescriptor | null;
  stream: ReturnType<typeof useStreamStatus>;
} {
  const namespace = target?.namespace;
  const name = target?.name;
  const uid = target?.uid;
  const identity = namespace && name && uid ? `${namespace}\0${name}\0${uid}` : null;
  const follow = useMemo(() => {
    if (identity === null) return null;
    const url =
      `/upstream/environments/v1/environments/${encodeURIComponent(namespace!)}/${encodeURIComponent(name!)}:watch` +
      `?target.uid=${encodeURIComponent(uid!)}`;
    return (handlers: ValueWatchHandlers<EnvironmentDescriptor>) =>
      followWatch(url, {
        onOpen: handlers.onOpen,
        onFrame: (result) => {
          const environment = fromJson(WatchEnvironmentResponseSchema, result).environment;
          const observedTarget = environment?.target;
          if (
            !environment ||
            !observedTarget ||
            observedTarget.namespace !== namespace ||
            observedTarget.name !== name ||
            observedTarget.uid !== uid
          )
            throw new Error("EnvironmentService returned a different target");
          handlers.onValue(environment);
        },
        onConnection: handlers.onConnection,
      });
  }, [identity, name, namespace, uid]);
  const { value: environment, connection } = useWatchValue(follow, false, identity);
  const stream = useStreamStatus(
    "Environment",
    identity === null ? DISABLED_ENVIRONMENT_CONNECTION : connection,
    identity !== null && environment === null ? "Waiting for environment snapshot" : null
  );
  return { environment, stream };
}
