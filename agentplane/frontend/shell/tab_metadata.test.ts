import { describe, expect, it } from "vitest";

import { SESSION_STATUS_MARKS } from "../ui/status_mark";
import { appDocumentTitle, sessionDocumentTitle } from "./tab_metadata";

describe("browser tab titles", () => {
  it.each([
    ["/", false, "Agentplane"],
    ["/actions", false, "Actions — Agentplane"],
    ["/actions/request-1", false, "Actions — Agentplane"],
    ["/environments", false, "Environments — Agentplane"],
    ["/system", false, "System — Agentplane"],
    ["/identities", false, "Identities — Agentplane"],
    ["/identities/fake-agent", false, "Identities — Agentplane"],
    ["/environments/work%20space", false, "work space — Agentplane"],
    ["/connection-enrollments/handle", false, "Connect account — Agentplane"],
    ["/actions", true, "Settings — Agentplane"],
  ])("names %s with settings=%s", (path, settingsOpen, expected) => {
    expect(appDocumentTitle(path, settingsOpen)).toBe(expected);
  });

  it("leads with the status glyph, then the session name and status label, falling back to a short id", () => {
    expect(sessionDocumentTitle("  Review PR  ", "12345678-0000", { kind: "running", tabLabel: "Running" })).toBe(
      `${SESSION_STATUS_MARKS.running.glyph} Review PR · Running — Agentplane`
    );
    expect(sessionDocumentTitle(null, "12345678-0000", { kind: "unknown", tabLabel: "Unknown" })).toBe(
      `${SESSION_STATUS_MARKS.unknown.glyph} Session 12345678 · Unknown — Agentplane`
    );
    expect(sessionDocumentTitle("Old spike", "12345678-0000", { kind: "archived", tabLabel: "Archived" })).toBe(
      `${SESSION_STATUS_MARKS.archived.glyph} Old spike · Archived — Agentplane`
    );
  });
});
