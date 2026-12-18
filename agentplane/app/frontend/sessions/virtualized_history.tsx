import { type JSX, type ReactNode, memo, useCallback, useMemo } from "react";
import { VirtualizedHistory as History } from "../../../../util/frontend/transcript/virtualized_history";
import type { ThreadEntity } from "../../../history_service/api/history/history_service_pb";
import { type ThreadWindow } from "./thread_sync";
import { rowKey, type HistoryRow } from "./history_rows";
import { HistoryRowView } from "./history_row_views";
import { revealEvidenceOnTap } from "./thread_evidence";
import { threadViewRecorder } from "./thread_view_recorder";
import { threadEntityKind, threadEntityTurnId } from "./thread_entity";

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
  history: Pick<ThreadWindow, "olderAvailable" | "loadingOlder" | "loadOlder" | "connection">;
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
  // Reused while rows are, so the virtualizer can reuse its plan and maps too.
  const items = useMemo(
    () =>
      rows.map((row) => ({
        key: rowKey(row),
        revision:
          `${row.kind}:` +
          row.entities
            .map(
              (entity) =>
                `${entity.projectionEpoch}:${threadEntityKind(entity)}:${entity.entityId}:${entity.revisionCursor}`
            )
            .join("|"),
        value: row,
        anchorKeys: row.entities.map((entity) => `${threadEntityKind(entity)}:${entity.entityId}`),
        dataAttributes: { "data-thread-anchor": row.entities[0].cursor.toString() },
        presentation: { kind: row.kind, entityCount: row.entities.length },
      })),
    [rows]
  );
  return (
    <History
      scopeId={threadId}
      label="Thread history"
      showJumpToLatest={running}
      earlier={{ available: history.olderAvailable, loading: history.loadingOlder, load: history.loadOlder }}
      tail={tail}
      onClick={revealEvidenceOnTap}
      diagnostics={threadViewRecorder}
      rows={items}
      renderRow={(row) => (
        <MemoizedHistoryRowView
          threadId={threadId}
          row={row}
          live={live}
          inputEchoes={inputEchoes}
          deliveryProgress={projectedProgress?.get(row.entities[0].entityId)}
          onInputEchoLoaded={onInputEchoLoaded}
        />
      )}
    />
  );
}
