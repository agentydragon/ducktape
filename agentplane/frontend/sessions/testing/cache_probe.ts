// Inspect the saved Session cache independently of the app's in-memory window.
interface Saved {
  entries: Uint8Array[];
  start: string;
  through: string;
  olderAvailable: boolean;
}

interface Held {
  entries: number;
  start: string;
  through: string;
  olderAvailable: boolean;
}

function read<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

async function openCache(): Promise<IDBDatabase | undefined> {
  const { storageBuckets } = navigator as Navigator & {
    storageBuckets: { keys(): Promise<string[]>; open(name: string): Promise<{ indexedDB: IDBFactory }> };
  };
  // Never create an empty database while polling for the first save.
  if (!(await storageBuckets.keys()).includes("agentplane-history")) return;
  const { indexedDB } = await storageBuckets.open("agentplane-history");
  const name = "agentplane-history-v2";
  if (!(await indexedDB.databases()).some((db) => db.name === name)) return;
  return read(indexedDB.open(name));
}

/** What the cache holds of `Session`; null if nothing, false if there is no cache database. */
async function saved(sessionId: string): Promise<Held | null | false> {
  const db = await openCache();
  if (!db) return false;
  try {
    const records = (await read(db.transaction("entries").objectStore("entries").getAll())) as {
      id: string;
      value: Saved;
    }[];
    // Records are keyed by [account, Session].
    const record = records.find(({ id }) => (JSON.parse(id) as [string, string])[1] === sessionId);
    if (record === undefined) return null;
    const { entries, start, through, olderAvailable } = record.value;
    return { entries: entries.length, start, through, olderAvailable };
  } finally {
    db.close();
  }
}

Object.assign(window, {
  cacheProbe: {
    saved,
    populated: async ({ sessionId, through }: { sessionId: string; through: number }) => {
      const held = await saved(sessionId);
      return held ? BigInt(held.through) >= BigInt(through) : false;
    },
  },
});
