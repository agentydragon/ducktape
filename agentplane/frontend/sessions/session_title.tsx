import { type JSX } from "react";
import type { SessionMetadata } from "../../app/api/app_service_pb";
import { Group } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";

import { itemMutation, useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { type SessionListItem } from "./inventory";
import { renameSession } from "./app_client";
import { InlineName } from "../ui/inline_name";
import { PendingMark } from "../ui/pending_mark";
import "./session_title.css";

function renameChange(sessionId: string, name: string | null): ReturnType<typeof itemMutation> {
  return itemMutation("session", sessionId, "rename", `Rename session ${name ?? sessionId}`);
}

/** The Session's name. The placeholder is the Session ID; a blank name clears it back to that. A refused rename shows
 * wherever the view puts `SessionRenameFailure`. */
export function SessionTitle({
  sessionId,
  sessionItem,
  className,
  onRenamed,
}: {
  sessionId: string;
  sessionItem: SessionListItem | null;
  /** The root element's, for the caller to place the title. */
  className?: string;
  onRenamed: (metadata: SessionMetadata) => void;
}): JSX.Element {
  const change = renameChange(sessionId, sessionItem?.metadata.name ?? null);
  const { mutate: rename } = useMutation({
    ...change,
    mutationFn: (name: string | null) => renameSession(sessionId, name),
    onSuccess: (metadata) => onRenamed(metadata),
  });

  return (
    <Group className={className} gap="xs" wrap="nowrap">
      <InlineName
        className="agentplane-conversation-title-name"
        label="Session name"
        name={sessionItem?.metadata.name ?? null}
        placeholder={sessionId}
        maxLength={200}
        disabled={sessionItem === null || sessionItem.historical === true}
        mark={<PendingMark mutationKey={change.mutationKey} />}
        onCommit={rename}
      />
    </Group>
  );
}

/** Why this Session's latest rename failed, until its next one. */
export function SessionRenameFailure({ sessionId }: { sessionId: string }): JSX.Element | null {
  return <ChangeFailure error={useMutationProgress(renameChange(sessionId, null).mutationKey).error} />;
}
