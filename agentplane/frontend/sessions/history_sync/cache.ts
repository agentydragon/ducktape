import { HistoryCache } from "../../storage/history_cache";

/**
 * The Events a reader holds of each Session, kept on disk so a Session opens at once on its next
 * visit: binary `EventEntry` messages and the `BodyCut`s of their bodies, with the cursors they
 * cover. Folded rows live in memory only.
 */
export interface SavedEvents extends SavedRange {
  /** Earlier, disjoint ranges, nearest first. Absent on single-range records. */
  earlier?: SavedRange[];
}

export interface SavedRange {
  entries: Uint8Array[];
  cuts: Uint8Array[];
  /** Every entry from this cursor through `through` is held; held entries below it are context. */
  start: string;
  through: string;
  olderAvailable: boolean;
}

export type SessionCache = HistoryCache<SavedEvents>;
export function openSessionCache(account: string | null, sessionId: string): Promise<SessionCache | null> {
  return HistoryCache.open(account, [sessionId], (saved: SavedEvents) =>
    [saved, ...(saved.earlier ?? [])].reduce(
      (sum, range) =>
        range.cuts.reduce(
          (n, cut) => n + cut.byteLength,
          range.entries.reduce((n, entry) => n + entry.byteLength, sum)
        ),
      0
    )
  );
}
