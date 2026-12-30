import type { SessionEventPage, SessionSummary, SyncStatus } from "../schema";
import { SessionsScreen } from "../sessions-screen";
import { mount } from "./mount";
import { pairedStatus } from "./pages";
import { serve } from "./routes";

/** Mounts the Sessions page listing `sessions`, each holding `events`. */
export function mountSessions(
  sessions: SessionSummary[],
  events: SessionEventPage | ((cursor: string | null) => SessionEventPage),
  status: SyncStatus = pairedStatus
): void {
  serve(status, sessions, events);
  mount(<SessionsScreen />);
}
