import { useCallback, useEffect, useRef, useState } from "react";

import type { StreamConnection } from "./stream_reader";

/** Common oneof shape of generated set-watch responses. */
export type CollectionFrame<T, S, R> =
  // CLEANUP(added 2026-12-24): Remove once no Agentplane server sends set-watch `snapshot` chunks.
  | { case: "snapshot"; value: S }
  | { case: "caughtUp" }
  | { case: "upsert"; value: T }
  | { case: "removed"; value: R }
  // Planned renewal: the server ends the stream, and the next connection starts a fresh snapshot.
  | { case: "reconnectRequired" }
  | { case: undefined };

/** A whole-window snapshot followed by strict changes and keepalive frames. */
export type DeltaCollectionFrame<T> =
  | { case: "snapshot"; value: readonly T[] }
  | { case: "delta"; value: ({ added: readonly T[] } | { upserted: readonly T[] }) & { removed: readonly string[] } }
  | { case: "heartbeat" };

/** How a watched collection keys its items. */
export type CollectionConfig<T, R> = {
  kind: string;
  /** The item's key; undefined or empty rejects the item as missing identity. */
  key: (item: T) => string | undefined;
  /** How a removal names a held item; a watch without one fails on a removal. */
  removal?: {
    /** The key of the item it removes; undefined or empty rejects the removal as missing identity. */
    key: (removed: R) => string | undefined;
    /** Whether it still names the held item, e.g. by UID; by default it does. */
    matches?: (held: T, removed: R) => boolean;
  };
  /** Whether `incoming` replaces the held item, e.g. a version fence; by default it does. Snapshots are not fenced. */
  supersedes?: (held: T, incoming: T) => boolean;
};

/**
 * Assemble one connection's collection. The stream opens with every current item, as upserts or
 * snapshot chunks, then `caughtUp`; a later `caughtUp` is a checkpoint. A removal before the first
 * `caughtUp` breaks the watch contract and throws. Callers own how to display a disconnected snapshot.
 */
export class WatchCollection<T, R = never> {
  private readonly items = new Map<string, T>();
  private complete = false;

  constructor(private readonly config: CollectionConfig<T, R>) {}

  get completed(): boolean {
    return this.complete;
  }

  beginSnapshot(): void {
    this.items.clear();
    this.complete = false;
  }

  /** Return whether the visible collection changed. */
  apply<S>(frame: CollectionFrame<T, S, R>, snapshotItems: (chunk: S) => readonly T[]): boolean {
    const { kind, removal } = this.config;
    switch (frame.case) {
      case "snapshot":
        if (this.complete) throw new Error(`Unexpected ${kind} snapshot`);
        for (const item of snapshotItems(frame.value)) this.open(item);
        return false;
      case "caughtUp":
        if (this.complete) return false;
        this.complete = true;
        return true;
      case "upsert":
        if (!this.complete) {
          this.open(frame.value);
          return false;
        }
        return this.put(frame.value);
      case "removed": {
        if (!this.complete) throw new Error(`${kind} removal before snapshot completion`);
        if (removal === undefined) throw new Error(`${kind} watch sent a removal`);
        const key = removal.key(frame.value);
        if (!key) throw new Error(`${kind} removal missing identity`);
        const held = this.items.get(key);
        if (held === undefined || (removal.matches && !removal.matches(held, frame.value))) return false;
        this.items.delete(key);
        return true;
      }
      case "reconnectRequired":
        return false;
      default:
        throw new Error(`Empty ${kind} watch frame`);
    }
  }

  /**
   * Replace a held item with a copy read outside the watch, e.g. a mutation's answer. Return whether
   * the visible collection changed. Before the snapshot completes it never does: the snapshot is newer.
   */
  replace(item: T): boolean {
    return this.complete && this.items.has(this.keyOf(item)) && this.put(item);
  }

  /** Replace the collection with a full read made outside the watch; like `replace`, only once complete. */
  reset(items: readonly T[]): boolean {
    if (!this.complete) return false;
    this.items.clear();
    for (const item of items) this.items.set(this.keyOf(item), item);
    return true;
  }

  snapshotValues(): T[] {
    return [...this.items.values()];
  }

  snapshotByKey(): ReadonlyMap<string, T> {
    return new Map(this.items);
  }

  private keyOf(item: T): string {
    const key = this.config.key(item);
    if (!key) throw new Error(`${this.config.kind} missing identity`);
    return key;
  }

  /** Add an item of the opening snapshot, which names each item once. */
  private open(item: T): void {
    const key = this.keyOf(item);
    if (this.items.has(key)) throw new Error(`Duplicate ${this.config.kind} snapshot key ${key}`);
    this.items.set(key, item);
  }

  private put(item: T): boolean {
    const key = this.keyOf(item);
    const held = this.items.get(key);
    if (held !== undefined && this.config.supersedes && !this.config.supersedes(held, item)) return false;
    this.items.set(key, item);
    return true;
  }
}

/** Assemble a whole-window snapshot followed by strict add/remove deltas. */
export class WatchDeltaCollection<T> {
  private readonly items = new Map<string, T>();
  private complete = false;

  constructor(private readonly config: Pick<CollectionConfig<T, never>, "kind" | "key">) {}

  beginSnapshot(): void {
    this.items.clear();
    this.complete = false;
  }

  apply(frame: DeltaCollectionFrame<T>): boolean {
    const { kind } = this.config;
    switch (frame.case) {
      case "snapshot":
        if (this.complete) throw new Error(`Unexpected ${kind} snapshot`);
        this.items.clear();
        for (const item of frame.value) {
          const key = this.keyOf(item);
          if (this.items.has(key)) throw new Error(`Duplicate ${kind} snapshot key ${key}`);
          this.items.set(key, item);
        }
        this.complete = true;
        return true;
      case "delta":
        if (!this.complete) throw new Error(`${kind} delta before snapshot`);
        for (const key of frame.value.removed) {
          if (!this.items.delete(key)) throw new Error(`${kind} removed an unknown key ${key}`);
        }
        for (const item of "added" in frame.value ? frame.value.added : frame.value.upserted) {
          const key = this.keyOf(item);
          if ("added" in frame.value && this.items.has(key)) throw new Error(`Duplicate ${kind} delta key ${key}`);
          this.items.set(key, item);
        }
        return true;
      case "heartbeat":
        if (!this.complete) throw new Error(`${kind} heartbeat before snapshot`);
        return false;
    }
  }

  snapshotValues(): T[] {
    return [...this.items.values()];
  }

  private keyOf(item: T): string {
    const key = this.config.key(item);
    if (!key) throw new Error(`${this.config.kind} missing identity`);
    return key;
  }
}

export type CollectionWatchHandlers<F> = {
  onOpen: () => void;
  onFrame: (frame: F) => void;
  onConnection: (connection: StreamConnection) => void;
};

export type CollectionWatch<T> = {
  /** The last complete collection, kept through a reconnect until the next snapshot completes; null before the first. */
  items: T[] | null;
  /** The active stream has published its snapshot checkpoint; retained items alone are not current. */
  current: boolean;
  connection: StreamConnection;
  /** Show a held item's copy read outside the watch, e.g. a mutation's answer. */
  replace: (item: T) => void;
  /** Show a full read of the collection made outside the watch. */
  reset: (items: readonly T[]) => void;
};

/**
 * Follow one snapshot/upsert/remove watch for the component's lifetime. `config`, `follow` and
 * `snapshotItems` must be stable (module-level or memoized): a changed one reopens the watch. A null
 * `follow` follows nothing.
 *
 * While a snapshot is replaying, `replace` and `reset` change only what is shown; its completion
 * then shows the newer snapshot.
 *
 * `resetKey` recreates the watch when its semantic selection changes but the `follow` callback does
 * not. It is useful for a client-side fence that is not part of the watch URL.
 */
export function useWatchCollection<T, S, R = never>(
  config: CollectionConfig<T, R>,
  follow: ((handlers: CollectionWatchHandlers<CollectionFrame<T, S, R>>) => () => void) | null,
  snapshotItems: (chunk: S) => readonly T[],
  clearOnReconnect = false,
  resetKey: string | null = null
): CollectionWatch<T> {
  const [items, setItems] = useState<T[] | null>(null);
  const [connection, setConnection] = useState<StreamConnection>(() => ({ phase: "connecting", since: Date.now() }));
  const [checkpoint, setCheckpoint] = useState(false);
  const collection = useRef<WatchCollection<T, R> | null>(null);
  useEffect(() => {
    setCheckpoint(false);
    if (follow === null) {
      setItems(null);
      return;
    }
    const watched = new WatchCollection(config);
    collection.current = watched;
    if (clearOnReconnect) {
      setItems(null);
      setConnection({ phase: "connecting", since: Date.now() });
    }
    const stop = follow({
      onOpen: () => {
        watched.beginSnapshot();
        setCheckpoint(false);
        if (clearOnReconnect) {
          setItems(null);
          setConnection({ phase: "connecting", since: Date.now() });
        }
      },
      onFrame: (frame) => {
        if (watched.apply(frame, snapshotItems)) {
          setItems(watched.snapshotValues());
          if (frame.case === "caughtUp") setCheckpoint(true);
        } else if (frame.case === "reconnectRequired") {
          setCheckpoint(false);
        }
      },
      onConnection: (next) => {
        if (next.phase !== "live") {
          setCheckpoint(false);
          if (clearOnReconnect) setItems(null);
        }
        setConnection(next);
      },
    });
    return () => {
      collection.current = null;
      stop();
    };
  }, [clearOnReconnect, config, follow, resetKey, snapshotItems]);
  const replace = useCallback(
    (item: T): void => {
      const watched = collection.current;
      if (watched?.completed) {
        if (watched.replace(item)) setItems(watched.snapshotValues());
        return;
      }
      const key = config.key(item);
      setItems(
        (current) =>
          current?.map((held) =>
            config.key(held) === key && (config.supersedes?.(held, item) ?? true) ? item : held
          ) ?? null
      );
    },
    [config]
  );
  const reset = useCallback((next: readonly T[]): void => {
    const watched = collection.current;
    setItems(watched?.reset(next) ? watched.snapshotValues() : [...next]);
  }, []);
  return { items, current: follow !== null && checkpoint && connection.phase === "live", connection, replace, reset };
}

export type DeltaCollectionWatch<T> = {
  items: T[] | null;
  connection: StreamConnection;
};

/** Follow a whole-window snapshot, strict deltas and heartbeats for a component's lifetime. */
export function useWatchDeltaCollection<T>(
  config: Pick<CollectionConfig<T, never>, "kind" | "key">,
  follow: ((handlers: CollectionWatchHandlers<DeltaCollectionFrame<T>>) => () => void) | null,
  clearOnReconnect = false
): DeltaCollectionWatch<T> {
  const [items, setItems] = useState<T[] | null>(null);
  const [connection, setConnection] = useState<StreamConnection>(() => ({ phase: "connecting", since: Date.now() }));
  useEffect(() => {
    if (follow === null) {
      setItems(null);
      return;
    }
    const watched = new WatchDeltaCollection(config);
    if (clearOnReconnect) {
      setItems(null);
      setConnection({ phase: "connecting", since: Date.now() });
    }
    const stop = follow({
      onOpen: () => {
        watched.beginSnapshot();
        if (clearOnReconnect) setItems(null);
        setConnection({ phase: "connecting", since: Date.now() });
      },
      onFrame: (frame) => {
        if (watched.apply(frame)) setItems(watched.snapshotValues());
      },
      onConnection: (next) => {
        if (clearOnReconnect && next.phase !== "live") setItems(null);
        setConnection(next);
      },
    });
    return () => stop();
  }, [clearOnReconnect, config, follow]);
  return { items, connection };
}
