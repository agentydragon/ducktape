(() => {
  // Inspect the persisted checkpoint independently of the app's in-memory cache.
  interface SavedRow {
    entityIndex?: string;
    item?: { textRef?: { ownerId: string; generation?: string; chunkCount: string } };
  }

  interface WindowEntry {
    id: string;
    value: {
      rows: [string, SavedRow][];
      position: { handle: string; offset: string };
      lowest: string;
      highest?: string;
    };
  }

  function read<T>(request: IDBRequest<T>): Promise<T> {
    return new Promise((resolve, reject) => {
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(request.error);
    });
  }

  async function openCache() {
    const { storageBuckets } = navigator as Navigator & {
      storageBuckets: { keys(): Promise<string[]>; open(name: string): Promise<{ indexedDB: IDBFactory }> };
    };
    // Never create an empty database while polling for the first checkpoint.
    if (!(await storageBuckets.keys()).includes("agentplane-history")) return;
    const { indexedDB } = await storageBuckets.open("agentplane-history");
    const name = "agentplane-history-v1";
    if (!(await indexedDB.databases()).some((db) => db.name === name)) return;
    return read(indexedDB.open(name));
  }

  async function inspect<T>(query: (store: IDBObjectStore) => Promise<T>) {
    const db = await openCache();
    if (!db) return false;
    try {
      return await query(db.transaction("entries").objectStore("entries"));
    } finally {
      db.close();
    }
  }

  async function edit(change: (entries: IDBObjectStore, tx: IDBTransaction) => Promise<void>) {
    const db = await openCache();
    if (!db) throw new Error("Missing history cache");
    try {
      const tx = db.transaction(["entries", "usage"], "readwrite");
      await change(tx.objectStore("entries"), tx);
      await new Promise<void>((resolve, reject) => {
        tx.oncomplete = () => resolve();
        tx.onabort = () => reject(tx.error);
      });
    } finally {
      db.close();
    }
  }

  async function windows(store: IDBObjectStore, thread: string) {
    const entries = (await read(store.getAll())) as WindowEntry[];
    return entries.filter((entry) => entry.id.includes(thread) && entry.id.endsWith("window"));
  }

  function corrupt({ thread, missing }: { thread: string; missing: "oldest" | "legacy" | "interior" }) {
    return edit(async (store) => {
      const saved = await windows(store, thread);
      if (!saved.length) throw new Error("No saved window");
      for (const entry of saved) {
        const value = entry.value;
        if (missing === "oldest") {
          const oldest = value.rows.findIndex(([, row]) => (row.entityIndex ?? "0") === value.lowest);
          if (oldest < 0) throw new Error("Missing lowest row before corruption");
          value.rows.splice(oldest, 1);
        } else if (missing === "legacy") {
          // A missing suffix looks contiguous if the upper boundary is inferred from surviving rows.
          if (value.highest == null) throw new Error("No upper boundary");
          const highest = BigInt(value.highest);
          value.rows = value.rows.filter(([, row]) => BigInt(row.entityIndex ?? "0") < highest);
          delete value.highest;
        } else {
          // Keep both boundaries intact so a boundary-only check misses the hole.
          const lowest = BigInt(value.lowest);
          const newest = value.rows.reduce((max, [, row]) => {
            const index = BigInt(row.entityIndex ?? "0");
            return index > max ? index : max;
          }, 0n);
          const hole = value.rows.findIndex(([, row]) => {
            const index = BigInt(row.entityIndex ?? "0");
            return row.item && index > lowest && index < newest;
          });
          if (hole < 0) throw new Error("No interior item in saved window");
          value.rows.splice(hole, 1);
        }
        store.put(entry);
      }
    });
  }

  Object.assign(window, {
    cacheProbe: {
      corrupt,
      ready: (thread: string) =>
        inspect(async (store) => (await windows(store, thread)).some((e) => e.value.rows.length > 1)),
      checkpoint: (thread: string) =>
        inspect(
          async (store) => (await windows(store, thread)).find((e) => e.value.highest !== undefined)?.value.position
        ),
      populated: (count: number) =>
        inspect(async (store) => {
          const ids = await read(store.getAllKeys());
          return ids.length >= count && ids.some((id) => typeof id === "string" && id.endsWith("window"));
        }),
      dropBody: ({ thread, item }: { thread: string; item: string }) =>
        edit(async (entries, tx) => {
          const saved = await windows(entries, thread);
          if (saved.length !== 1) throw new Error("Expected one saved window for " + thread);
          const { id: windowId, value } = saved[0];
          const ref = value.rows.find(([, row]) => row.item?.textRef?.ownerId === item)?.[1].item?.textRef;
          if (!ref) throw new Error("No saved text reference for " + item);
          // Body keys share the window's account, thread and epoch prefix.
          const textField = 1; // THREAD_PAYLOAD_FIELD_TEXT
          const id =
            windowId.slice(0, -"window".length) +
            JSON.stringify([textField, ref.ownerId, ref.generation ?? "0", ref.chunkCount]);
          if ((await read(entries.getKey(id))) === undefined) throw new Error("Missing cached revision " + id);
          entries.delete(id);
          tx.objectStore("usage").delete(id);
        }),
    },
  });
})();
