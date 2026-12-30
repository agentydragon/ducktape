import { Code, ConnectError } from "@connectrpc/connect";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useEffect, useRef } from "react";
import { itemMutation, useMutationProgress } from "../transport/query";
import { appServiceClient } from "../transport/app_service_client";
import { PendingMark } from "../ui/pending_mark";
import { ChangeFailure } from "../ui/change_failure";

// Only the end of the actual conversation acknowledges a checkpoint. Virtualization
// may mount an overscan row before it scrolls into view.
function readChange(id: string): ReturnType<typeof itemMutation> {
  return itemMutation("authored-thread", id, "seen", `Mark Thread ${id.slice(0, 8)} read`);
}

export function ReadProgress({ id }: { id: string }): JSX.Element | null {
  const { mutationKey } = readChange(id);
  const { pending, shownBy } = useMutationProgress(mutationKey);
  return pending ? (
    <span ref={shownBy} className="authored-read-progress">
      <PendingMark mutationKey={mutationKey} />
    </span>
  ) : null;
}

export function ReadFailure({ id }: { id: string }): JSX.Element | null {
  const { error } = useMutationProgress(readChange(id).mutationKey);
  return <ChangeFailure size="xs" error={error && `Could not mark read: ${error}`} />;
}

export function ThreadReadMarker({ id, change }: { id: string; change: bigint }): JSX.Element {
  const { mutate } = useMutation({
    ...readChange(id),
    mutationFn: (seenChange: bigint) => appServiceClient.markThreadSeen({ threadId: id, seenChange }),
    retry: (attempt, error) =>
      attempt < 3 &&
      error instanceof ConnectError &&
      [Code.Unavailable, Code.DeadlineExceeded, Code.ResourceExhausted].includes(error.code),
  });
  const target = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!target.current || !change) return;
    let visible = false;
    let timer: number | undefined;
    let sent = false;
    function schedule() {
      window.clearTimeout(timer);
      if (!sent && visible && document.visibilityState === "visible" && document.hasFocus())
        timer = window.setTimeout(() => {
          sent = true;
          mutate(change, {
            onError: () => {
              sent = false;
            },
          });
        }, 400);
    }
    const observer = new IntersectionObserver(([entry]) => {
      visible = !!entry?.isIntersecting;
      schedule();
    });
    observer.observe(target.current);
    window.addEventListener("focus", schedule);
    window.addEventListener("blur", schedule);
    window.addEventListener("online", schedule);
    document.addEventListener("visibilitychange", schedule);
    return () => {
      observer.disconnect();
      window.clearTimeout(timer);
      window.removeEventListener("focus", schedule);
      window.removeEventListener("blur", schedule);
      window.removeEventListener("online", schedule);
      document.removeEventListener("visibilitychange", schedule);
    };
  }, [id, change, mutate]);
  return <div ref={target} aria-hidden="true" style={{ height: 1 }} />;
}
