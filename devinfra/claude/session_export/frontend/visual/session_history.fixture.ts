import "@mantine/core/styles.css";

import { mountSessions } from "../testing/mount_sessions";
import {
  latestFirstOlderEvents,
  latestFirstPageEvents,
  latestFirstSessionEventPage,
  sessionPage,
} from "../testing/pages";

/** A session whose older events are one page behind the ones it opens with. */
function mountPagedHistory(): void {
  mountSessions(sessionPage.data, (cursor) =>
    cursor === latestFirstPageEvents[0]?.event_id
      ? latestFirstSessionEventPage([...latestFirstOlderEvents].reverse(), false)
      : latestFirstSessionEventPage([...latestFirstPageEvents].reverse(), true)
  );
}

declare global {
  interface Window {
    sessionHistory: { mountPagedHistory: typeof mountPagedHistory };
  }
}
window.sessionHistory = { mountPagedHistory };
