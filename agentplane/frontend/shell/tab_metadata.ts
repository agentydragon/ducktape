import { SESSION_STATUS_MARKS, type SessionStatusKind } from "../ui/status_mark";

export const DEFAULT_APP_TITLE = "Agentplane";

export interface SessionTabStatus {
  kind: SessionStatusKind;
  label: string;
  tabLabel: string;
  closed?: boolean;
  stale?: boolean;
}

/** The shell's non-session routes, named so their browser tabs identify the current surface. */
export function appDocumentTitle(pathname: string, settingsOpen: boolean): string {
  if (settingsOpen) return `Settings — ${DEFAULT_APP_TITLE}`;
  if (pathname === "/actions" || pathname.startsWith("/actions/")) return `Actions — ${DEFAULT_APP_TITLE}`;
  if (pathname === "/dock") return `Workspace — ${DEFAULT_APP_TITLE}`;
  if (pathname === "/system") return `System — ${DEFAULT_APP_TITLE}`;
  if (pathname === "/volumes") return `Volumes — ${DEFAULT_APP_TITLE}`;
  if (pathname === "/environments") return `Environments — ${DEFAULT_APP_TITLE}`;
  if (pathname === "/identities" || pathname.startsWith("/identities/")) return `Identities — ${DEFAULT_APP_TITLE}`;
  if (pathname.startsWith("/environments/")) {
    const encodedName = pathname.slice("/environments/".length).split("/")[0];
    let name = encodedName;
    try {
      name = decodeURIComponent(encodedName);
    } catch {
      // Keep the encoded route segment as a legible fallback for a malformed URL.
    }
    return `${name} — ${DEFAULT_APP_TITLE}`;
  }
  if (pathname.startsWith("/connection-enrollments/")) return `Connect account — ${DEFAULT_APP_TITLE}`;
  return DEFAULT_APP_TITLE;
}

/** What a session's tab title needs of its status: the kind picks the leading glyph, the label is the text. */
type SessionTabTitleStatus = Pick<SessionTabStatus, "kind" | "tabLabel" | "closed">;

/** The glyph leads because a narrow tab truncates the end of a title, and the status label with it. */
export function sessionDocumentTitle(
  name: string | null | undefined,
  threadId: string,
  status: SessionTabTitleStatus
): string {
  const identity = name?.trim() || `Session ${threadId.slice(0, 8)}`;
  return `${status.closed ? "□ " : ""}${SESSION_STATUS_MARKS[status.kind].glyph} ${identity} · ${status.tabLabel} — ${DEFAULT_APP_TITLE}`;
}
