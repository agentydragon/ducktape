import { Divider } from "@mantine/core";
import { type JSX, type ReactNode, memo, useCallback } from "react";
import { VirtualizedHistory as History } from "../../../util/frontend/transcript/virtualized_history";
import type { ThreadEntity } from "../../history_service/api/history_service_pb";
import { type ThreadWindow } from "./thread_sync";
import { entityRowKey, rowKey, type HistoryRow } from "./history_rows";
import { HistoryRowView } from "./history_row_views";
import { revealEvidenceOnTap } from "./thread_evidence";
import { threadViewRecorder } from "./thread_view_recorder";
import { threadEntityKind, threadEntityTurnId } from "./thread_entity";
import { Placeholder } from "../ui/placeholder";

const MemoizedHistoryRowView = memo(HistoryRowView);

export interface VirtualizedHistoryProps {
  threadId: string;
  rows: HistoryRow[];
  inputEchoes: ReadonlyMap<string, string>;
  onInputEchoLoaded: (commandId: string) => void;
  tail?: ReactNode;
  projectedProgress?: ReadonlyMap<string, JSX.Element | null>;
  running: boolean;
  activeTurn: string | null;
  history: Pick<
    ThreadWindow,
    "olderAvailable" | "loadingOlderSince" | "loadOlder" | "connection" | "position" | "previous" | "leftAt"
  >;
}

export function VirtualizedHistory({
  threadId,
  rows,
  inputEchoes,
  onInputEchoLoaded,
  tail,
  projectedProgress,
  running,
  activeTurn,
  history,
}: VirtualizedHistoryProps): JSX.Element {
  const live = useCallback(
    (entity: ThreadEntity) => running && threadEntityTurnId(entity) === activeTurn,
    [running, activeTurn]
  );
  const boundary = history.leftAt;
  const firstNew = boundary === undefined ? -1 : rows.findIndex((row) => row.entities[0].cursor > boundary);
  const lastRead = boundary === undefined ? undefined : firstNew < 0 ? rows.at(-1) : rows[firstNew - 1];
  return (
    <History
      scopeId={threadId}
      label="Session history"
      position={history.position}
      loadNewer={history.previous?.rows ? history.previous.loadNewer : undefined}
      showJumpToLatest={!history.previous?.rows && (running || !!history.position)}
      earlier={{
        available: !history.previous?.rows && history.olderAvailable,
        loading: history.loadingOlderSince !== null,
        load: history.loadOlder,
        placeholder: (
          <Placeholder waitingFor="Earlier messages" since={history.loadingOlderSince} shape="lines" count={3} />
        ),
      }}
      tail={tail}
      onClick={revealEvidenceOnTap}
      diagnostics={threadViewRecorder}
      rows={rows.map((row) => ({
        key: rowKey(row),
        revision:
          `${row.kind}:${row === lastRead}:` +
          row.entities
            .map(
              (entity) =>
                `${entity.projectionEpoch}:${threadEntityKind(entity)}:${entity.entityId}:${entity.revisionCursor}`
            )
            .join("|"),
        value: row,
        // An older page can prepend entities to the first row's group, which then takes their key:
        // the reader anchored on the row finds it again by its entities' keys.
        anchorKeys: row.entities.map(entityRowKey),
        dataAttributes: { "data-thread-anchor": row.entities[0].cursor.toString() },
        presentation: { kind: row.kind, entityCount: row.entities.length },
      }))}
      renderRow={(row) => (
        <>
          <MemoizedHistoryRowView
            threadId={threadId}
            row={row}
            live={live}
            inputEchoes={inputEchoes}
            deliveryProgress={projectedProgress?.get(row.entities[0].entityId)}
            onInputEchoLoaded={onInputEchoLoaded}
          />
          {row === lastRead && <Divider my="xs" color="blue" label="New since your last visit" />}
        </>
      )}
    />
  );
}
