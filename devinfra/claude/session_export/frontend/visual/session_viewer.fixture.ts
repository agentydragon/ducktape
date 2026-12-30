import "@mantine/core/styles.css";

import { mountSessions } from "../testing/mount_sessions";
import {
  longCommandActivityDetail,
  longCommandActivitySessionEvents,
  longCommandActivityTitle,
  narrationSession,
  narrationSessionEvents,
  noisySession,
} from "../testing/noisy-session";
import {
  eventPage,
  localCommandEventPage,
  markdownEventPage,
  markdownSession,
  peerHoldEventPage,
  peerMessageEventPage,
  sessionPage,
  unpairedStatus,
} from "../testing/pages";
import { wholeSession } from "../testing/routes";

const sessions = sessionPage.data;

function mountConversation(): void {
  mountSessions(sessions, eventPage);
}
function mountUnpaired(): void {
  mountSessions(sessions, eventPage, unpairedStatus);
}
function mountPeerHold(): void {
  mountSessions(sessions, peerHoldEventPage);
}
function mountPeerMessage(): void {
  mountSessions(sessions, peerMessageEventPage);
}
function mountLocalCommands(): void {
  mountSessions(sessions, localCommandEventPage);
}
function mountMarkdown(): void {
  mountSessions([markdownSession], markdownEventPage);
}
function mountNarration(): void {
  mountSessions([narrationSession], wholeSession(narrationSessionEvents));
}
/** Returns the text the completed command's activity shows. */
function mountLongCommand(): { title: string; detail: string } {
  mountSessions([noisySession], wholeSession(longCommandActivitySessionEvents));
  return { title: longCommandActivityTitle, detail: longCommandActivityDetail };
}

declare global {
  interface Window {
    /** Set by the script in the Markdown message, if sanitizing ever lets it run. */
    __sessionMarkdownFixtureExecuted?: unknown;
    sessionViewer: {
      mountConversation: typeof mountConversation;
      mountUnpaired: typeof mountUnpaired;
      mountPeerHold: typeof mountPeerHold;
      mountPeerMessage: typeof mountPeerMessage;
      mountLocalCommands: typeof mountLocalCommands;
      mountMarkdown: typeof mountMarkdown;
      mountNarration: typeof mountNarration;
      mountLongCommand: typeof mountLongCommand;
    };
  }
}
window.sessionViewer = {
  mountConversation,
  mountUnpaired,
  mountPeerHold,
  mountPeerMessage,
  mountLocalCommands,
  mountMarkdown,
  mountNarration,
  mountLongCommand,
};
