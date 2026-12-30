import "@mantine/core/styles.css";

import { registerRoutes } from "../../testing/fetch_mock";
import { sessionFixtures } from "../testing/session_routes";
import { mountSessionScreen, sessionScreenRoutes } from "../testing/session_screen";
import rollout from "../../testing/realistic_rollout.json";
import reportedRows from "../../testing/reported_rollout.json";
import { visualNativeSpec } from "../../environments/testing/environment_inventory";
import { IDLE_SESSION } from "../testing/session_ids";
import { confirmedInput, item, inSession, viewState } from "../testing/session_rows";
import { ItemKind, TurnStatus } from "../../../proto/event_pb";
import { Harness } from "../../../proto/session_pb";
import type { SessionViewEntity } from "../../../history_service/api/history_service_pb";

registerRoutes(...sessionScreenRoutes);

function realisticRolloutRows(sessionId: string, entries: typeof rollout | typeof reportedRows): SessionViewEntity[] {
  const rows = entries.map((entry, index) => {
    const cursor = index + 1;
    const id = `rollout-${cursor}`;
    const turn = `rollout-turn-${entry.turn}`;
    if (entry.kind === "input") {
      if (entry.text === null) throw new Error("Rollout input requires text");
      return confirmedInput(cursor, id, id, [], entry.text, { sessionId, turnId: turn });
    }
    let kind: ItemKind;
    switch (entry.kind) {
      case "tool":
        kind = ItemKind.TOOL_CALL;
        break;
      case "reasoning":
        kind = ItemKind.REASONING;
        break;
      case "assistant":
        kind = ItemKind.ASSISTANT_TEXT;
        break;
      default:
        throw new Error(`Unknown rollout item kind: ${entry.kind}`);
    }
    return item(cursor, id, kind, entry.text, {
      sessionId,
      turn,
      tool: entry.tool ?? undefined,
      arguments: entry.arguments ?? undefined,
      output: entry.output ?? undefined,
      failed: entry.failed,
    });
  });
  return [inSession(sessionId, viewState(entries.length, null)), ...rows];
}

/** Serves the idle Session as a finished Codex run named `name`, whose history is `entries`. */
function serveRollout(name: string, entries: typeof rollout | typeof reportedRows): void {
  sessionFixtures.mapSession = (session) =>
    session.metadata.sessionId === IDLE_SESSION
      ? {
          ...session,
          metadata: { ...session.metadata, name },
          summary: {
            ...session.summary,
            lastTurnStatus: TurnStatus.COMPLETED,
            attached: {
              ...session.summary.attached!,
              spec: visualNativeSpec(Harness.CODEX, "ready-environment"),
              activeTurnId: "",
            },
          },
        }
      : session;
  sessionFixtures.sessionViewRows = (id) => realisticRolloutRows(id, entries);
}

export const rolloutsVisual: {
  mountSessionScreen: typeof mountSessionScreen;
  completedRollout(): void;
  reportedRollout(): void;
} = {
  mountSessionScreen,
  completedRollout: () => serveRollout("Completed diagnostic run", rollout),
  reportedRollout: () => serveRollout("Reported session excerpt", reportedRows),
};

declare global {
  interface Window {
    rolloutsVisual: typeof rolloutsVisual;
  }
}
window.rolloutsVisual = rolloutsVisual;
