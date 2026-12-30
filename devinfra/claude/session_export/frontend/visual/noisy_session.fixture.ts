import "@mantine/core/styles.css";

import { mountSessions } from "../testing/mount_sessions";
import { noisySession, noisySessionEvents } from "../testing/noisy-session";
import { sidebarSessions } from "../testing/pages";
import { wholeSession } from "../testing/routes";

const eventCount = noisySessionEvents.length;

function mountNoisySession(): void {
  mountSessions([noisySession], wholeSession(noisySessionEvents));
}
function mountManySessions(): void {
  mountSessions(sidebarSessions, wholeSession(noisySessionEvents));
}

declare global {
  interface Window {
    noisySession: {
      eventCount: number;
      mountNoisySession: typeof mountNoisySession;
      mountManySessions: typeof mountManySessions;
    };
  }
}
window.noisySession = { eventCount, mountNoisySession, mountManySessions };
