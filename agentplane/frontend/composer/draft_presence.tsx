import { createContext, type ReactNode, type JSX, useContext, useEffect, useMemo, useSyncExternalStore } from "react";
import { followConnect } from "../transport/connect";
import { appServiceClient } from "../transport/app_service_client";
import { Listeners } from "../transport/listeners";

export const authoredDraftKey = (id: string): string => "authored:" + id;

type Observation = { account: string; any: boolean; other: boolean; pending: boolean };

class DraftPresence extends Listeners {
  private account = "";
  private attempted = false;
  // Only server responses establish this partition, never an offline draft hint.
  cacheAccount = (): string | null | undefined => this.account || (this.attempted ? null : undefined);
  // Only a successful per-Thread draft read authorizes a warm restore in this document.
  private verifiedThreads = new Set<string>();
  private setAccount(account: string): void {
    if (account !== this.account) {
      this.verifiedThreads.clear();
      this.remote.clear();
      this.observations.clear();
      this.account = account;
    }
  }
  verifyThread(thread: string, account: string): void {
    this.setAccount(account);
    this.verifiedThreads.add(thread);
  }
  verifiedAccount(thread: string): string | null {
    return this.verifiedThreads.has(thread) ? this.account : null;
  }
  private remote = new Set<string>();
  private observations = new Map<string, Observation>();
  private active: string | null = null;

  observe(thread: string, state: Observation): void {
    this.active = thread;
    this.observations.set(thread, state);
    this.notify();
  }
  leave(thread: string): void {
    if (this.active === thread) this.active = null;
    this.notify();
  }
  has(thread: string): boolean {
    const local = this.observations.get(thread);
    if (local && (!this.account || local.account === this.account))
      return thread === this.active ? local.other : local.any;
    return this.remote.has(thread);
  }
  follow = (): (() => void) => {
    const controller = new AbortController();
    let busy = false;
    let again = false;
    let retry: number | undefined;
    const refresh = async () => {
      if (busy) {
        again = true;
        return;
      }
      window.clearTimeout(retry);
      busy = true;
      const before = new Map(this.observations);
      try {
        const summary = await appServiceClient.listDraftPresence({}, { signal: controller.signal });
        if (controller.signal.aborted || !summary.accountKey) return;
        this.setAccount(summary.accountKey);
        this.remote = new Set([...summary.sessionIds, ...summary.authoredThreadIds.map(authoredDraftKey)]);
        for (const [thread, obs] of before) {
          if (
            this.observations.get(thread) === obs &&
            (obs.account !== this.account ||
              (thread !== this.active && (!obs.pending || this.remote.has(thread) === obs.any)))
          )
            this.observations.delete(thread);
        }
        this.notify();
      } catch {
        if (!controller.signal.aborted) retry = window.setTimeout(onRefresh, 5000);
      } finally {
        if (!this.attempted && !controller.signal.aborted) {
          this.attempted = true;
          this.notify();
        }
        busy = false;
        if (again && !controller.signal.aborted) {
          again = false;
          onRefresh();
        }
      }
    };
    const onRefresh = (): void => {
      void refresh();
    };
    onRefresh();
    const stop = followConnect((options) => appServiceClient.watchDraftChanges({}, options), {
      onFrame: onRefresh,
      onConnection: () => {},
    });
    window.addEventListener("focus", onRefresh);
    return () => {
      controller.abort();
      stop();
      window.clearTimeout(retry);
      window.removeEventListener("focus", onRefresh);
    };
  };
}
const Context = createContext<DraftPresence | null>(null);
export function DraftPresenceProvider({ children }: { children: ReactNode }): JSX.Element {
  const presence = useMemo(() => new DraftPresence(), []);
  useEffect(() => presence.follow(), [presence]);
  return <Context.Provider value={presence}>{children}</Context.Provider>;
}
export const useDraftPresence = (): DraftPresence | null => useContext(Context);
const noopSubscribe = () => () => {};
export function useHasDraft(thread: string | undefined): boolean {
  const presence = useDraftPresence();
  return useSyncExternalStore(presence?.subscribe ?? noopSubscribe, () => !!thread && !!presence?.has(thread));
}

export function useCacheAccount(): string | null | undefined {
  const presence = useDraftPresence();
  return useSyncExternalStore(presence?.subscribe ?? noopSubscribe, presence?.cacheAccount ?? (() => null));
}
