interface Entry {
  id: string;
  version: string;
  value: unknown;
}
const DATABASE = "agentplane-history-v2";
// Rows folded from Electric shapes, which no reader opens any more.
const RETIRED_DATABASE = "agentplane-history-v1";
interface UsageRow {
  id: string;
  bytes: number;
  used: number;
}
const emptyUsage = (): HistoryCacheUsage => ({ sessions: 0, bytes: 0 });

let opening: Promise<IDBDatabase> | undefined;

function historyBuckets() {
  return (
    navigator as Navigator & {
      storageBuckets?: { keys(): Promise<string[]>; open(name: string): Promise<{ indexedDB: IDBFactory }> };
    }
  ).storageBuckets;
}

// Explicit logout removes this bucket via Clear-Site-Data. Never fall back to the
// default bucket, which also holds data unrelated to conversation history.
async function openHistoryDatabase(): Promise<IDBDatabase> {
  const buckets = historyBuckets();
  if (!buckets) throw new Error("Named storage buckets unavailable");
  const { indexedDB } = await buckets.open("agentplane-history");
  // Deleting a large database can take long: never wait for it, nor delete stores in an upgrade.
  indexedDB.deleteDatabase(RETIRED_DATABASE);
  return new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open(DATABASE, 2);
    request.onupgradeneeded = ({ oldVersion }) => {
      if (oldVersion === 1) {
        // Migrate only the counters. The saved Session windows and their eviction order stay intact.
        const totals = request.transaction!.objectStore("totals");
        const read = totals.get("history");
        read.onsuccess = () => {
          const { threads, bytes } = read.result as { threads: number; bytes: number };
          totals.put({ sessions: threads, bytes }, "history");
        };
        return;
      }
      const db = request.result;
      db.createObjectStore("entries", { keyPath: "id" });
      db.createObjectStore("usage", { keyPath: "id" }).createIndex("eviction", "used");
      db.createObjectStore("totals").put(emptyUsage(), "history");
    };
    request.onblocked = () => reject(new Error("Cache upgrade blocked"));
    request.onerror = () => reject(request.error);
    request.onsuccess = () => {
      const db = request.result;
      db.onversionchange = () => {
        db.close();
        opening = undefined;
      };
      resolve(db);
    };
  });
}

function database(): Promise<IDBDatabase> {
  return (opening ??= openHistoryDatabase().catch((error: unknown) => {
    opening = undefined;
    throw error;
  }));
}

function result<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

function finished(tx: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve();
    tx.onabort = () => reject(tx.error);
  });
}

export interface HistoryCacheUsage {
  sessions: number;
  bytes: number;
}

/** Read the cache-wide counters without changing any entry's last-use time. */
export async function readHistoryCacheUsage(): Promise<HistoryCacheUsage | null> {
  const buckets = historyBuckets();
  if (!buckets) return null;
  if (!(await buckets.keys()).includes("agentplane-history")) return emptyUsage();
  const tx = (await database()).transaction("totals");
  return result<HistoryCacheUsage>(tx.objectStore("totals").get("history"));
}

function updateTotals(tx: IDBTransaction, change: (total: HistoryCacheUsage) => void): void {
  const totals = tx.objectStore("totals");
  const get = totals.get("history");
  get.onsuccess = () => {
    const total = get.result as HistoryCacheUsage;
    change(total);
    totals.put(total, "history");
  };
}

// Evict the sessions used longest ago first. Read only metadata while selecting victims; the
// origin's other stores (notably pending input) are untouched.
async function trim(db: IDBDatabase, bytes: number): Promise<void> {
  const tx = db.transaction(["entries", "usage", "totals"], "readwrite");
  const done = finished(tx);
  const removed = emptyUsage();
  const cursor = tx.objectStore("usage").index("eviction").openCursor();
  cursor.onsuccess = () => {
    const row = cursor.result;
    if (!row || bytes <= 0) {
      if (removed.sessions)
        updateTotals(tx, (total) => {
          total.sessions -= removed.sessions;
          total.bytes -= removed.bytes;
        });
      return;
    }
    const meta = row.value as UsageRow;
    removed.sessions++;
    removed.bytes += meta.bytes;
    bytes -= meta.bytes;
    tx.objectStore("entries").delete(meta.id);
    row.delete();
    row.continue();
  };
  await done;
}

let nextEstimate = 0;
async function makeRoom(db: IDBDatabase): Promise<void> {
  if (Date.now() < nextEstimate) return;
  nextEstimate = Date.now() + 60_000;
  const estimate = await navigator.storage?.estimate?.();
  if (estimate?.quota && estimate.usage && estimate.usage > estimate.quota * 0.9)
    await trim(db, estimate.usage - estimate.quota * 0.8);
}

export class HistoryCache<T> {
  private constructor(
    private db: IDBDatabase,
    private id: string,
    private size: (value: T) => number
  ) {}
  // The version last read or written; a save replaces only that one.
  private version: string | null = null;
  private writable = true;

  static async open<V>(
    account: string | null,
    key: string[],
    size: (value: V) => number
  ): Promise<HistoryCache<V> | null> {
    if (!account) return null;
    try {
      return new HistoryCache(await database(), JSON.stringify([account, ...key]), size);
    } catch (error) {
      console.warn("Session cache unavailable", error);
      return null;
    }
  }

  /** The session's snapshot, marked as used now. */
  async read(): Promise<T | null> {
    try {
      const tx = this.db.transaction(["entries", "usage"], "readwrite");
      const store = tx.objectStore("usage");
      const reading = tx.objectStore("entries").get(this.id);
      const used = store.get(this.id);
      used.onsuccess = () => {
        if (used.result) store.put({ ...used.result, used: Date.now() });
      };
      const [entry] = await Promise.all([result<Entry | undefined>(reading), finished(tx)]);
      // Read even an entry this reader cannot use, so a save knows its version and can replace it.
      this.version = entry?.version ?? null;
      return (entry?.value as T | undefined) ?? null;
    } catch (error) {
      console.warn("Could not read the saved session", error);
      return null;
    }
  }

  /** Replace or discard the snapshot only if another tab hasn't replaced it since our read. */
  async save(saved: T | null): Promise<void> {
    if (!this.writable) return;
    const bytes = saved === null ? 0 : this.size(saved);
    const version = saved === null ? null : crypto.randomUUID();
    const commit = async () => {
      const tx = this.db.transaction(["entries", "usage", "totals"], "readwrite");
      const done = finished(tx);
      const entries = tx.objectStore("entries");
      const old = entries.get(this.id);
      old.onsuccess = () => {
        if ((old.result?.version ?? null) !== this.version) {
          console.warn("The saved session was changed or removed elsewhere: no longer saving it");
          this.writable = false;
          return;
        }
        const meta = tx.objectStore("usage").get(this.id);
        meta.onsuccess = () => {
          const previous = meta.result as UsageRow | undefined;
          updateTotals(tx, (total) => {
            total.sessions += Number(saved !== null) - Number(!!previous);
            total.bytes += bytes - (previous?.bytes ?? 0);
          });
        };
        if (saved === null) {
          entries.delete(this.id);
          tx.objectStore("usage").delete(this.id);
          return;
        }
        entries.put({ id: this.id, version, value: saved });
        tx.objectStore("usage").put({ id: this.id, used: Date.now(), bytes });
      };
      await done;
    };
    try {
      await makeRoom(this.db);
      try {
        await commit();
      } catch (error) {
        if (!(error instanceof DOMException) || error.name !== "QuotaExceededError") throw error;
        await trim(this.db, Math.max(4 * 1024 * 1024, bytes * 2));
        await commit();
      }
      if (this.writable) this.version = version;
    } catch (error) {
      console.warn("Could not save the session: it stops being saved", error);
      this.writable = false;
    }
  }
}
