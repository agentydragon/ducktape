import { Code, ConnectError } from "@connectrpc/connect";
import { create } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { useEffect, useMemo, useState, useSyncExternalStore } from "react";

import { DraftAttachmentSchema, type DraftAttachment } from "../../app/api/app_service_pb";
import { followConnect } from "../transport/connect";
import { appServiceClient } from "../transport/app_service_client";
import { Listeners } from "../transport/listeners";
import { Operation } from "../../proto/command_pb";
import { MAX_DISPATCH_BATCH } from "./client";
import { readDispatchReceipts } from "./dispatch_workset";
import type { LocalCommandSnapshot } from "./local_commands";

import { useDraftPresence } from "./draft_presence";

interface Draft {
  revisionId: string;
  text: string;
  updatedAt: number;
}

interface Edit extends Draft {
  baseRevisionId: string;
}

interface Snapshot {
  drafts: Draft[];
  editor: Draft | null;
  notice: string | null;
  problem: string | null;
  pendingSync: "local" | "unconfirmed-local" | null;
}

export function countUnsentDrafts(drafts: readonly Draft[], editor: Draft | null): number {
  return drafts.filter((draft) => draft.revisionId !== editor?.revisionId && draft.text.trim() !== "").length;
}

const EMPTY: Snapshot = { drafts: [], editor: null, notice: null, problem: null, pendingSync: null };
const SYNC_DELAY = 450;
const ACCOUNT_HINT = "agentplane:drafts:last-verified-account";
const OFFLINE_SELECTION = "agentplane:drafts:unverified:";
const OFFLINE_EDITS = "agentplane:drafts:unverified-edits:";

// UUIDv8 leaves 90 random bits for each live composer and 32 for its edits.
// A restored tab only replays stored IDs. It never resumes another writer's counter.
function writerPrefix(): string {
  const id = crypto.randomUUID();
  return id.slice(0, 14) + "8" + id.slice(15, -8);
}

// Storage order need not match ancestry. Coalesce only adjacent parent/child
// edges with consecutive counters. Gaps and other writers may be independent.
function sequences(ordered: Edit[]): Edit[][] {
  const runs: Edit[][] = [];
  for (const edit of ordered) {
    const run = runs.at(-1);
    const parent = run?.at(-1);
    if (
      run &&
      parent?.text &&
      edit.text &&
      edit.baseRevisionId === parent.revisionId &&
      edit.revisionId[14] === "8" &&
      edit.revisionId.slice(0, -8) === parent.revisionId.slice(0, -8) &&
      parseInt(edit.revisionId.slice(-8), 16) === parseInt(parent.revisionId.slice(-8), 16) + 1
    ) {
      run.push(edit);
    } else runs.push([edit]);
  }
  return runs;
}

// A post can finish after the author navigates away and reopens this Thread.
// Keep just the in-flight editor so its acknowledgement sees the latest selection.
const posting = new Map<string, ComposerDrafts>();

export class ComposerDrafts extends Listeners {
  private writer = writerPrefix();
  private ordinal = 0;
  private submitted = new Set<string>();
  private recoverReceipts = true;
  private checkingReceipts = false;
  private account = "";
  private shared: Draft[] = [];
  private pending = new Map<string, Edit>();
  private snapshot = EMPTY;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private syncing = false;
  private again = false;
  private selectionChanged = false;
  private storageFailed = false;

  private readonly attachment: DraftAttachment;

  constructor(
    private readonly threadId: string,
    private readonly presence: ReturnType<typeof useDraftPresence> = null,
    kind: "session" | "authored" = "session"
  ) {
    super();
    this.attachment = create(DraftAttachmentSchema, {
      target:
        kind === "authored" ? { case: "authoredThreadId", value: threadId } : { case: "sessionId", value: threadId },
    });
    const account = presence?.verifiedAccount(this.scope);
    if (account) {
      try {
        this.restorePartition(account);
      } catch {
        this.storageFailed = true;
      }
    }
  }

  private get scope(): string {
    return this.attachment.target.case === "authoredThreadId" ? "authored:" + this.threadId : this.threadId;
  }

  private restorePartition(account: string): void {
    this.account = account;
    this.restoreEditor();
    this.restoreCachedList();
    this.readPending();
    this.publish();
  }

  restoreOffline = (): void => {
    if (this.account || this.selectionChanged) return;
    try {
      const account = sessionStorage.getItem(ACCOUNT_HINT);
      if (account && !navigator.onLine) {
        // The same tab last verified this partition. Do not write to the server until a new
        // authenticated listing succeeds. A different account invalidates the restored view.
        this.restorePartition(account);
        return;
      } else {
        const raw = sessionStorage.getItem(OFFLINE_SELECTION + this.scope);
        if (raw) this.snapshot = { ...this.snapshot, editor: JSON.parse(raw) as Draft };
        const edits = sessionStorage.getItem(OFFLINE_EDITS + this.scope);
        if (edits) for (const edit of JSON.parse(edits) as Edit[]) this.pending.set(edit.revisionId, edit);
      }
      this.publish();
    } catch {
      this.storageFailed = true;
    }
  };

  private restoreEditor(): void {
    const raw = sessionStorage.getItem(this.prefix + "selection");
    if (raw) this.snapshot = { ...this.snapshot, editor: JSON.parse(raw) as Draft };
  }

  private restoreCachedList(): void {
    const raw = localStorage.getItem(this.prefix + "cache");
    if (raw) this.shared = JSON.parse(raw) as Draft[];
  }

  private cacheList(): void {
    try {
      const key = this.prefix + "cache";
      const data = JSON.stringify(this.shared);
      if (localStorage.getItem(key) !== data) localStorage.setItem(key, data);
    } catch {
      // The list is a disposable cache. Pending edits are persisted separately.
    }
  }

  externalUpdate = (event: StorageEvent): void => {
    if (!this.account || event.storageArea !== localStorage || !event.key?.startsWith(this.prefix)) return;
    // Draining removes acknowledged edits before the refreshed server list is cached.
    if (event.newValue === null) return;
    try {
      this.restoreCachedList();
      this.readPending();
      this.publish();
    } catch {
      // The next listing repairs the cache.
    }
  };

  private get prefix(): string {
    return `agentplane:drafts:${this.account}:${this.scope}:`;
  }

  getAccount = (): string => this.account;
  getSnapshot = (): Snapshot => this.snapshot;

  private publish(patch: Partial<Snapshot> = {}): void {
    const drafts = new Map(this.shared.map((draft) => [draft.revisionId, draft]));
    for (const edit of this.ordered()) {
      drafts.delete(edit.baseRevisionId);
      if (edit.text) drafts.set(edit.revisionId, edit);
    }
    this.snapshot = {
      ...this.snapshot,
      ...patch,
      drafts: [...drafts.values()].sort((a, b) => b.updatedAt - a.updatedAt),
      pendingSync: this.pending.size === 0 ? null : this.storageFailed ? "unconfirmed-local" : "local",
    };
    this.notify();
  }

  private setEditor(editor: Draft | null, patch: Partial<Snapshot> = {}): void {
    this.selectionChanged = true;
    this.publish({ ...patch, editor });
    this.rememberEditor();
  }

  private rememberEditor(): void {
    try {
      const key = this.account ? this.prefix + "selection" : OFFLINE_SELECTION + this.scope;
      const editor = this.snapshot.editor;
      if (editor) {
        // Retain the pinned snapshot: an open tab can hold a retired revision.
        sessionStorage.setItem(key, JSON.stringify(editor));
      } else sessionStorage.removeItem(key);
    } catch {
      this.storageFailed = true;
      this.publish({ problem: "Couldn’t save the draft on this device." });
    }
  }

  open = (draft: Draft | null): void => {
    this.setEditor(draft, { notice: null });
  };

  change = (text: string): void => {
    const previous = this.snapshot.editor;
    if (text === (previous?.text ?? "")) return;
    const edit = this.record(previous?.revisionId ?? "", text);
    this.setEditor(text ? edit : null, { notice: null });
  };

  post = async (publish: (revisionId: string, text: string) => Promise<void>): Promise<void> => {
    const { editor } = this.snapshot;
    const account = this.account;
    if (!editor || !account || posting.has(this.prefix)) return;
    const key = this.prefix;
    posting.set(key, this);
    this.publish();
    try {
      await publish(editor.revisionId, editor.text);
      if (this.account === account) this.sent(editor.revisionId);
    } finally {
      posting.delete(key);
      this.publish();
    }
  };

  get posting(): boolean {
    return posting.get(this.prefix) === this;
  }

  static authored(id: string, presence: ReturnType<typeof useDraftPresence>): ComposerDrafts {
    const store = new ComposerDrafts(id, presence, "authored");
    const active = posting.get(store.prefix);
    return active?.getAccount() === store.account ? active : store;
  }

  sent = (revisionId: string | undefined = this.snapshot.editor?.revisionId): void => {
    if (!revisionId) return;
    if (this.attachment.target.case === "authoredThreadId") {
      // PostThreadMessage has confirmed publication. Retire this revision
      // even if the editor has since moved on to another one.
      this.record(revisionId, "");
      this.publish();
    } else {
      // Session Send persisted only the local outbox. Wait for a receipt.
      this.submitted.add(revisionId);
    }
    if (this.snapshot.editor?.revisionId === revisionId) this.setEditor(null, { notice: null });
    this.schedule();
  };

  private record(baseRevisionId: string, text: string): Edit {
    if (this.ordinal > 0xffffffff) {
      this.writer = writerPrefix();
      this.ordinal = 0;
    }
    // Empty edits retire a base without creating their own revision.
    const revisionId = text ? this.writer + (this.ordinal++).toString(16).padStart(8, "0") : crypto.randomUUID();
    const edit = { baseRevisionId, revisionId, text, updatedAt: Date.now() };
    this.pending.set(edit.revisionId, edit);
    this.persist(edit);
    this.schedule();
    return edit;
  }

  private persist(edit: Edit): void {
    try {
      if (this.account) localStorage.setItem(this.prefix + edit.revisionId, JSON.stringify(edit));
      else sessionStorage.setItem(OFFLINE_EDITS + this.scope, JSON.stringify([...this.pending.values()]));
    } catch {
      this.storageFailed = true;
      this.publish({ problem: "Couldn’t save the draft on this device." });
    }
  }

  private forget(id: string): void {
    this.pending.delete(id);
    try {
      localStorage.removeItem(this.prefix + id);
    } catch {
      this.storageFailed = true;
    }
  }

  private ordered(): Edit[] {
    const edits = this.pending;
    const ordered: Edit[] = [];
    const seen = new Set<string>();
    function visit(edit: Edit): void {
      if (seen.has(edit.revisionId)) return;
      seen.add(edit.revisionId);
      const parent = edits.get(edit.baseRevisionId);
      if (parent) visit(parent);
      ordered.push(edit);
    }
    edits.forEach(visit);
    return ordered;
  }

  private readPending(): void {
    try {
      const found = new Set<string>();
      for (let index = 0; index < localStorage.length; index++) {
        const key = localStorage.key(index);
        if (!key?.startsWith(this.prefix) || key === this.prefix + "cache") continue;
        const raw = localStorage.getItem(key);
        if (!raw) continue;
        const edit = JSON.parse(raw) as Edit;
        found.add(edit.revisionId);
        this.pending.set(edit.revisionId, edit);
      }
      if (!this.storageFailed) {
        for (const id of this.pending.keys()) {
          if (!found.has(id)) {
            this.pending.delete(id);
          }
        }
      }
    } catch {
      this.storageFailed = true;
    }
  }

  private async list(): Promise<void> {
    const payload = await appServiceClient.listThreadDrafts({ attachment: this.attachment });
    if (!payload.accountKey) throw new Error("Draft account unavailable");
    if (this.account && this.account !== payload.accountKey) {
      this.pending.clear();
      this.submitted.clear();
      this.recoverReceipts = true;
      this.snapshot = EMPTY;
      this.selectionChanged = false;
    }
    const starting = !this.account || this.account !== payload.accountKey;
    const unverified = !this.account ? this.snapshot.editor : null;
    this.account = payload.accountKey;
    this.presence?.verifyThread(this.scope, this.account);
    try {
      sessionStorage.setItem(ACCOUNT_HINT, this.account);
    } catch {
      this.storageFailed = true;
    }
    this.shared = payload.drafts.map((draft) => ({
      revisionId: draft.revisionId,
      text: draft.text,
      updatedAt: draft.updatedAt ? timestampDate(draft.updatedAt).getTime() : 0,
    }));
    if (starting) {
      for (const edit of this.pending.values()) this.persist(edit);
      try {
        if (unverified || this.selectionChanged) this.rememberEditor();
        else this.restoreEditor();
        sessionStorage.removeItem(OFFLINE_SELECTION + this.scope);
        sessionStorage.removeItem(OFFLINE_EDITS + this.scope);
      } catch {
        this.storageFailed = true;
      }
    }
    this.cacheList();
  }

  schedule = (): void => {
    clearTimeout(this.timer);
    this.timer = setTimeout(() => void this.sync(), SYNC_DELAY);
  };

  follow = (): (() => void) => {
    let retry: number | undefined;
    const schedule = () => {
      window.clearTimeout(retry);
      // Neither an unacknowledged write nor a dispatch receipt wakes the draft watch.
      const awaitingReceipt =
        this.attachment.target.case === "sessionId" &&
        this.shared.some((draft) => this.recoverReceipts || this.submitted.has(draft.revisionId));
      if (this.snapshot.problem || this.snapshot.pendingSync || awaitingReceipt)
        retry = window.setTimeout(this.refresh, 15000);
    };
    const unsubscribe = this.subscribe(schedule);
    const stop = followConnect(
      (options) => appServiceClient.watchDraftChanges({ attachment: this.attachment }, options),
      { onFrame: this.refresh, onConnection: () => {} }
    );
    return () => {
      stop();
      unsubscribe();
      window.clearTimeout(retry);
    };
  };

  refresh = (): void => {
    void this.sync();
  };

  private async write(run: Edit[]): Promise<void> {
    const first = run[0];
    const last = run[run.length - 1];
    let result;
    try {
      result = await appServiceClient.writeThreadDraft({
        attachment: this.attachment,
        accountKey: this.account,
        baseRevisionId: first.baseRevisionId,
        text: last.text,
        ...(run.length === 1
          ? { revisionId: last.revisionId }
          : { sequence: { firstRevisionId: first.revisionId, lastRevisionId: last.revisionId } }),
      });
    } catch (error) {
      // An old replica rejects sequences. An overlapping drain, including a lost
      // response, can have saved any prefix. Replay the original operations so
      // the server preserves each revision's fork decision.
      if (
        run.length === 1 ||
        !(error instanceof ConnectError) ||
        (error.code !== Code.InvalidArgument && error.code !== Code.Aborted)
      )
        throw error;
      for (const edit of run) await this.write([edit]);
      return;
    }
    const separated = result.separated && this.ownsEditorDescendant(first.revisionId);
    // Keep the picker current even if the next request fails.
    this.shared = this.shared.filter((draft) => draft.revisionId !== first.baseRevisionId);
    if (last.text) this.shared = [last, ...this.shared.filter((draft) => draft.revisionId !== last.revisionId)];
    for (const edit of run) this.forget(edit.revisionId);
    if (separated) this.publish({ notice: "Saved as a separate draft" });
  }

  private async drain(): Promise<void> {
    // Refresh inside the lock: a sibling may have retired and removed pending operations.
    this.readPending();
    this.publish();
    const runs = sequences(this.ordered());
    for (const run of runs) await this.write(run);
    if (runs.length > 0) {
      // Acknowledged changes no longer need an indicator even while the list refreshes.
      this.publish();
      await this.list();
    }
  }

  private ownsEditorDescendant(id: string): boolean {
    let candidate = this.snapshot.editor?.revisionId;
    while (candidate) {
      if (candidate === id) return true;
      candidate = this.pending.get(candidate)?.baseRevisionId;
    }
    return false;
  }

  observeOutbox(local: LocalCommandSnapshot): void {
    for (const { command } of local.commands) {
      if (command.operation.case === "submitInput") this.submitted.add(command.commandId);
    }
  }

  private async checkReceipts(): Promise<void> {
    if (this.checkingReceipts) return;
    // A reload can outlive the local command and its echo. Reconcile saved
    // drafts once at startup, then check only inputs this tab knows were sent.
    const account = this.account;
    const candidates = this.shared.filter((draft) => this.recoverReceipts || this.submitted.has(draft.revisionId));
    this.checkingReceipts = true;
    try {
      for (let offset = 0; offset < candidates.length; offset += MAX_DISPATCH_BATCH) {
        const batch = candidates.slice(offset, offset + MAX_DISPATCH_BATCH);
        const rows = await readDispatchReceipts(
          this.threadId,
          batch.map((draft) => draft.revisionId),
          new AbortController().signal
        );
        if (this.account !== account) return;
        for (const [index, { result }] of rows.entries()) {
          if (result.case !== "dispatch") continue;
          const receipt = result.value;
          const command = receipt.command;
          const draft = batch[index];
          if (
            receipt.operation === Operation.SUBMIT_INPUT &&
            command?.commandId === draft.revisionId &&
            command.operation.case === "submitInput" &&
            command.operation.value.text === draft.text
          ) {
            this.record(draft.revisionId, "");
            this.submitted.delete(draft.revisionId);
          }
        }
      }
      this.recoverReceipts = false;
    } catch (error) {
      // A receipt outage must not block saving drafts. Retry on the next sync.
      console.warn("Could not verify submitted drafts", error);
    } finally {
      this.checkingReceipts = false;
      this.publish();
    }
  }

  private async sync(): Promise<void> {
    if (this.syncing) {
      this.again = true;
      return;
    }
    this.syncing = true;
    try {
      await this.list();
      if (navigator.locks) await navigator.locks.request(this.prefix, () => this.drain());
      else await this.drain();
      if (this.attachment.target.case === "sessionId") void this.checkReceipts();
      this.publish({ problem: this.storageFailed ? "Couldn’t save the draft on this device." : null });
    } catch {
      this.publish({
        problem: this.storageFailed
          ? "Couldn’t save the draft."
          : this.account
            ? "Draft sync unavailable"
            : this.attachment.target.case === "authoredThreadId"
              ? "Draft sync unavailable · waiting to verify account"
              : "Draft sync unavailable · kept in this tab",
      });
    } finally {
      this.syncing = false;
      if (this.again) {
        this.again = false;
        this.schedule();
      }
    }
  }
}

export interface ComposerDraftState extends Snapshot {
  verified: boolean;
  posting: boolean;
  post: ComposerDrafts["post"];
  pickerOpen: boolean;
  setPickerOpen: (opened: boolean) => void;
  open: (draft: Draft | null) => void;
  change: (text: string) => void;
  sent: (revisionId?: string) => void;
}

export function useComposerDrafts(threadId: string, local: LocalCommandSnapshot | "authored"): ComposerDraftState {
  // The draft-only composer unmounts when History arrives. Keep the picker with this tab's selection.
  const [pickerOpen, setPickerOpen] = useState(false);
  const presence = useDraftPresence();
  const kind = local === "authored" ? "authored" : "session";
  const store = useMemo(
    () => (kind === "authored" ? ComposerDrafts.authored(threadId, presence) : new ComposerDrafts(threadId, presence)),
    [threadId, presence, kind]
  );
  const snapshot = useSyncExternalStore(store.subscribe, store.getSnapshot);
  useEffect(() => {
    if (local !== "authored") store.observeOutbox(local);
  }, [store, local]);
  useEffect(() => {
    const publish = () => {
      const { drafts, editor, pendingSync } = store.getSnapshot();
      const account = store.getAccount();
      if (!account) return;
      presence?.observe(threadId, {
        account,
        any: countUnsentDrafts(drafts, null) > 0,
        other: countUnsentDrafts(drafts, editor) > 0,
        pending: pendingSync !== null,
      });
    };
    const unsubscribe = kind === "session" ? store.subscribe(publish) : null;
    store.restoreOffline();
    if (kind === "session") publish(); // A revisited Session already has a selection on its first render.
    store.refresh();
    window.addEventListener("storage", store.externalUpdate);
    window.addEventListener("focus", store.refresh);
    window.addEventListener("online", store.refresh);
    const stop = store.follow();
    return () => {
      unsubscribe?.();
      if (kind === "session") presence?.leave(threadId);
      window.removeEventListener("storage", store.externalUpdate);
      window.removeEventListener("focus", store.refresh);
      window.removeEventListener("online", store.refresh);
      stop();
    };
  }, [store, presence, threadId, kind]);
  return {
    ...snapshot,
    verified: !!store.getAccount(),
    posting: store.posting,
    post: store.post,
    pickerOpen,
    setPickerOpen,
    open: store.open,
    change: store.change,
    sent: store.sent,
  };
}
