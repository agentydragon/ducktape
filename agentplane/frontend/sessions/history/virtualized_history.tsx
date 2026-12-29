import { Divider } from "@mantine/core";
import { type JSX, type ReactNode, memo, useCallback } from "react";
import { VirtualizedHistory as History } from "../../../../util/frontend/transcript/virtualized_history";
import type { SessionViewEntity } from "../../../history_service/api/history_service_pb";
import { type HistoryWindow } from "./sync_context";
import { entityRowKey, rowKey, type HistoryRow } from "./rows";
import { HistoryRowView } from "./row_views";
import { revealEvidenceOnTap } from "./evidence";
import { sessionViewRecorder } from "./view_recorder";
import { sessionViewEntityKind, sessionViewEntityTurnId } from "./entity";
import { Placeholder } from "../../ui/placeholder";

const MemoizedHistoryRowView = memo(HistoryRowView);

export interface VirtualizedHistoryProps {
  sessionId: string;
  rows: HistoryRow[];
  inputEchoes: ReadonlyMap<string, string>;
  onInputEchoLoaded: (commandId: string) => void;
  tail?: ReactNode;
  projectedProgress?: ReadonlyMap<string, JSX.Element | null>;
  running: boolean;
  activeTurn: string | null;
  history: Pick<
    HistoryWindow,
    "olderAvailable" | "loadingOlderSince" | "loadOlder" | "connection" | "position" | "previous" | "leftAt"
  >;
}

export function VirtualizedHistory({
  sessionId,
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
    (entity: SessionViewEntity) => running && sessionViewEntityTurnId(entity) === activeTurn,
    [running, activeTurn]
  );
  const boundary = history.leftAt;
  const firstNew = boundary === undefined ? -1 : rows.findIndex((row) => row.entities[0].cursor > boundary);
  const lastRead = boundary === undefined ? undefined : firstNew < 0 ? rows.at(-1) : rows[firstNew - 1];
  return (
    <History
      scopeId={sessionId}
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
      diagnostics={sessionViewRecorder}
      rows={rows.map((row) => ({
        key: rowKey(row),
        revision:
          `${row.kind}:${row === lastRead}:` +
          row.entities
            .map(
              (entity) =>
                `${entity.projectionEpoch}:${sessionViewEntityKind(entity)}:${entity.entityId}:${entity.revisionCursor}`
            )
            .join("|"),
        value: row,
        // An older page can prepend entities to the first row's group, which then takes their key:
        // the reader anchored on the row finds it again by its entities' keys.
        anchorKeys: row.entities.map(entityRowKey),
        dataAttributes: { "data-session-anchor": row.entities[0].cursor.toString() },
        presentation: { kind: row.kind, entityCount: row.entities.length },
      }))}
      renderRow={(row) => (
        <>
          <MemoizedHistoryRowView
            sessionId={sessionId}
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
