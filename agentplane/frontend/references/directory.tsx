/**
 * The one place the app looks up an Environment, Identity or Session it refers to by UID, for `links.tsx`. Each kind
 * comes from one shared watch: the Environment inventory, the Sessions provider's metadata, and an Identities watch
 * opened here while any Identity reference is on screen.
 */
import { createContext, type JSX, type ReactNode, useCallback, useContext, useEffect, useMemo, useState } from "react";

import { useOptionalEnvironmentsLive } from "../environments/live";
import { useIdentitiesWhile } from "../policy/watch";
import { useSessionInventory } from "../sessions/live";
import type { StreamStatus } from "../transport/stream_status";

/** What a reference's UID resolves to. A watch that has caught up once answers from its last complete set, also
 * through a reconnect: the view around the reference marks that as last seen. */
export type Resolution =
  /** Nothing to look it up in: no directory is mounted, as in an Action card gallery. */
  | { kind: "unresolved" }
  /** The watch that would answer has not caught up yet; `stream` is null until it opens. */
  | { kind: "waiting"; stream: StreamStatus | null }
  /** `name` is undefined for an object that exists without one (a Session never named). */
  | { kind: "found"; name: string | undefined }
  /** The watch's complete set does not hold it. */
  | { kind: "gone" };

interface Names {
  byUid: ReadonlyMap<string, string | undefined> | null;
  stream: StreamStatus | null;
}

interface Directory {
  environments: Names | null;
  identities: Names;
  sessions: Names | null;
  /** Keeps the Identities watch open until the returned release. */
  readIdentities: () => () => void;
}

const DirectoryContext = createContext<Directory | null>(null);

/** Mounted once inside the Environment and Sessions providers, so every reference shares their watches. */
export function ReferenceDirectoryProvider({ children }: { children: ReactNode }): JSX.Element {
  const environments = useOptionalEnvironmentsLive();
  const [identityReaders, setIdentityReaders] = useState(0);
  const identities = useIdentitiesWhile(identityReaders > 0);
  const sessions = useSessionInventory();
  const readIdentities = useCallback(() => {
    setIdentityReaders((count) => count + 1);
    return () => setIdentityReaders((count) => count - 1);
  }, []);
  const environmentSnapshot = environments?.snapshot;
  const environmentNames = useMemo(
    () => environmentSnapshot && new Map(environmentSnapshot.map(({ uid, name }) => [uid, name])),
    [environmentSnapshot]
  );
  const identityList = identities.identities;
  const identityNames = useMemo(
    () =>
      identityList &&
      new Map(identityList.flatMap(({ identity }) => (identity ? [[identity.uid, identity.name] as const] : []))),
    [identityList]
  );
  const sessionMetadata = sessions?.metadata;
  const sessionNames = useMemo(
    () => sessionMetadata && new Map([...sessionMetadata].map(([id, metadata]) => [id, metadata.name])),
    [sessionMetadata]
  );
  const directory: Directory = {
    environments: environments && { byUid: environmentNames ?? null, stream: environments.stream },
    identities: { byUid: identityNames, stream: identities.status },
    sessions: sessions && { byUid: sessionNames ?? null, stream: sessions.stream },
    readIdentities,
  };
  return <DirectoryContext.Provider value={directory}>{children}</DirectoryContext.Provider>;
}

function resolve(names: Names | null | undefined, uid: string, gone: Resolution): Resolution {
  if (!names) return { kind: "unresolved" };
  if (!names.byUid) return { kind: "waiting", stream: names.stream };
  return names.byUid.has(uid) ? { kind: "found", name: names.byUid.get(uid) } : gone;
}

export function useEnvironmentResolution(uid: string): Resolution {
  return resolve(useContext(DirectoryContext)?.environments, uid, { kind: "gone" });
}

export function useIdentityResolution(uid: string): Resolution {
  const directory = useContext(DirectoryContext);
  const read = directory?.readIdentities;
  useEffect(() => read?.(), [read]);
  return resolve(directory?.identities, uid, { kind: "gone" });
}

/** A Session the metadata watch does not list has no App metadata, so no name; it is not gone, since the Dispatcher
 * deletes no Session. */
export function useSessionResolution(id: string): Resolution {
  return resolve(useContext(DirectoryContext)?.sessions, id, { kind: "found", name: undefined });
}
