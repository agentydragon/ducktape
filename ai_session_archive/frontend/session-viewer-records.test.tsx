// @vitest-environment happy-dom

import { act } from "react";
import { afterEach, expect, it } from "vitest";

import { deferred } from "../../util/frontend/testing/deferred";
import type { EventPage, EventRecord, SessionPage } from "./schema";
import type { SessionBrowserApi } from "./api";
import type { SessionSummary } from "./openapi_schema";
import { createSessionSummary, sessionFixtureApi } from "./testing/fixtures/session-data";
import {
  cleanupViewer,
  findControl,
  flush,
  renderViewer,
  scrollToEarlierRecords,
  toggleKind,
  waitForQueriesToSettle,
} from "./testing/viewer";

afterEach(cleanupViewer);

it("does not prepend an older event page after switching sessions", async () => {
  const pending = deferred<EventPage<EventRecord>>();
  const eventRequests: Array<[string, string]> = [];
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    listEvents(sessionId, versionId, cursor, signal) {
      eventRequests.push([sessionId, versionId]);
      if (sessionId === "codex-thread-1" && cursor === 2) return pending.promise;
      return sessionFixtureApi.listEvents(sessionId, versionId, cursor, signal);
    },
  };
  const view = await renderViewer(api, "/?kind=main&kind=subagent&kind=unknown");

  await scrollToEarlierRecords(view);
  await act(async () => {
    findControl(view, "Inspect a local transcript").click();
    await flush();
  });
  await waitForQueriesToSettle(view);
  expect(view.textContent).toContain("Review this local conversation.");

  pending.resolve({
    data: [
      {
        ordinal: 5,
        timestamp: "2026-10-28T16:21:00Z",
        kind: "assistant",
        parsed: { type: "assistant", message: { content: [{ type: "text", text: "Stale page content" }] } },
        raw_base64: btoa('{"type":"assistant","message":{"content":[{"type":"text","text":"Stale page content"}]}}'),
        parse_error: null,
      },
    ],
    next_cursor: null,
  });
  await act(async () => flush());

  expect(view.textContent).toContain("Review this local conversation.");
  expect(eventRequests).toContainEqual(["claude-session-1", "claude-version-1"]);
  expect(eventRequests).not.toContainEqual(["claude-session-1", "codex-version-2"]);
  expect(view.textContent).not.toContain("Stale page content");
});

it.each(["harness", "kind"])("does not append a session page after changing the %s filter", async (filter) => {
  const pending = deferred<SessionPage<SessionSummary>>();
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    async listSessions(query, signal) {
      if (query.cursor !== undefined) return pending.promise;
      const page = await sessionFixtureApi.listSessions(query, signal);
      return { data: page.data.slice(0, 1), next_cursor: query.harness === undefined ? "older" : null };
    },
  };
  const view = await renderViewer(api, "/?kind=main&kind=subagent&kind=unknown");

  await act(async () => {
    findControl(view, "Load more sessions").click();
    await Promise.resolve();
  });
  if (filter === "harness") {
    const harness = view.querySelector<HTMLSelectElement>('select[aria-label="Filter by harness"]');
    expect(harness).not.toBeNull();
    await act(async () => {
      harness!.value = "claude";
      harness!.dispatchEvent(new Event("change", { bubbles: true }));
      await flush();
    });
  } else {
    await toggleKind(view, "main");
    await toggleKind(view, "unknown");
  }
  expect(view.textContent).toContain("Inspect a local transcript");

  pending.resolve({
    data: [
      createSessionSummary({
        id: "stale-session",
        machine_id: "thinkpad",
        harness: "codex",
        session_kind: "main",
        title: "Stale session page",
      }),
    ],
    next_cursor: null,
  });
  await act(async () => flush());

  expect(view.textContent).not.toContain("Stale session page");
  expect(view.textContent).toContain("Inspect a local transcript");
});

it("keeps commentary visible and pairs a tool's arguments, output and source records", async () => {
  const view = await renderViewer(sessionFixtureApi, "/sessions/mixed-transcript-fixture");
  const tool = view.querySelector<HTMLElement>('[data-activity-step="tool"]')!;
  const group = findControl(tool, "read_build_log");
  expect(group.getAttribute("aria-expanded")).toBe("false");
  expect(view.textContent).toContain("missing test configuration");
  expect(view.textContent).toContain("I will inspect the build log.");
  expect(view.textContent).not.toContain("Fixture build output");
  await act(async () => group.click());
  expect(tool.textContent).toContain("read_build_log");
  expect(tool.textContent).toContain("Arguments");
  expect(tool.textContent).toContain("Fixture build output");
  const rawControl = findControl(tool, "Raw JSONL record");
  await act(async () => rawControl.click());
  const rawPanel = document.getElementById(rawControl.getAttribute("aria-controls")!)!;
  expect(rawPanel.querySelectorAll('[role="region"][aria-label="Raw JSONL record"]')).toHaveLength(3);
  expect(rawPanel.textContent).toContain('"call_id": "build-log"');
  expect(rawPanel.textContent).toContain("function_call_output");
});

it("retains an open result step when prepend supplies its matching call", async () => {
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    async listEvents(sessionId, versionId, cursor, signal) {
      const page = await sessionFixtureApi.listEvents(sessionId, versionId, undefined, signal);
      return cursor === undefined
        ? { data: page.data.filter((record) => record.ordinal >= 6), next_cursor: 6 }
        : { data: page.data.filter((record) => record.ordinal < cursor), next_cursor: null };
    },
  };
  const view = await renderViewer(api, "/sessions/mixed-transcript-fixture");
  await act(async () =>
    findControl(view.querySelector<HTMLElement>('[data-activity-step="tool"]')!, "Tool result").click()
  );
  expect(view.textContent).toContain("The call is outside the loaded records");
  await scrollToEarlierRecords(view);
  expect(
    findControl(view.querySelector<HTMLElement>('[data-activity-step="tool"]')!, "read_build_log").getAttribute(
      "aria-expanded"
    )
  ).toBe("true");
  expect(view.textContent).toContain("Arguments");
  expect(view.textContent).toContain("Fixture build output");
  expect(view.textContent).not.toContain("The call is outside the loaded records");
});

it("renders session-shaped Codex work without bookkeeping or unavailable reasoning placeholders", async () => {
  const view = await renderViewer(sessionFixtureApi, "/sessions/codex-work-fixture");
  expect(view.textContent).toContain("The components are shared.");
  expect(view.textContent).toContain("Context compacted");
  expect(view.textContent).not.toContain("Structured record;");
  expect(view.querySelectorAll("[data-activity-step]")).toHaveLength(0);
  expect(view.textContent).not.toContain("item completed");
  await act(async () => findControl(view, "1 tool call, 2 reasoning steps").click());
  expect(view.querySelectorAll('[data-activity-step="reasoning"]')).toHaveLength(1);
  const reasoning = view.querySelector<HTMLElement>('[data-activity-step="reasoning"]')!;
  await act(async () => findControl(reasoning, "Reasoning").click());
  expect(reasoning.textContent).toContain("Pair tool calls by their recorded call ID.");
  expect(reasoning.textContent).toContain("Keep commentary outside the work group");
});

it.each(["encrypted", "unknown"])("distinguishes %s agent messages without guessing at body fields", async (kind) => {
  const parsed = {
    type: "response_item",
    payload: {
      type: "agent_message",
      author: "/root/reviewer",
      recipient: "/root",
      ...(kind === "encrypted"
        ? {
            content: [
              {
                type: "input_text",
                text: "Message Type: MESSAGE\nTask name: /root\nSender: /root/reviewer\nPayload:\n",
              },
              { type: "encrypted_content", encrypted_content: "ciphertext" },
            ],
          }
        : { message: "Do not guess that this is the body." }),
    },
  };
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    async listEvents() {
      return {
        data: [
          { ordinal: 1, parsed, kind: "agent_message", timestamp: null, raw_base64: btoa(JSON.stringify(parsed)) },
        ],
        next_cursor: null,
      };
    },
  };
  const view = await renderViewer(api);
  const step = view.querySelector<HTMLElement>(
    `[data-activity-step="${kind === "encrypted" ? "subagent" : "record"}"]`
  )!;
  expect(step).not.toBeNull();
  await act(async () => findControl(step, kind === "encrypted" ? "Agent message" : "agent message").click());
  expect(view.textContent).not.toContain("Message content unavailable");
  if (kind === "encrypted") {
    expect(step.textContent).toContain("Message body is encrypted in the archive.");
    expect(step.textContent).not.toContain("ciphertext");
    expect(step.textContent).not.toContain("Payload:");
  } else {
    expect(step.textContent).not.toContain("Do not guess that this is the body.");
    await act(async () => findControl(step, "Raw JSONL record").click());
    expect(view.textContent).toContain("Do not guess that this is the body.");
  }
});

it("keeps records without readable content compact and inspectable", async () => {
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    async listEvents() {
      return {
        data: [
          { ordinal: 1, parsed: null, kind: "Null record", timestamp: null, raw_base64: btoa("null") },
          {
            ordinal: 2,
            parsed: { type: "future_record", opaque: [1, 2] },
            kind: null,
            timestamp: null,
            raw_base64: btoa('{"type":"future_record","opaque":[1,2]}'),
          },
        ],
        next_cursor: null,
      };
    },
  };
  const view = await renderViewer(api);
  expect(view.textContent).not.toContain("Structured record;");
  for (const [ordinal, label, raw] of [
    [1, "Null record", "null"],
    [2, "future_record", '{"type":"future_record","opaque":[1,2]}'],
  ] as const) {
    const record = view.querySelector<HTMLElement>(`[data-event-ordinal="${ordinal}"]`)!;
    expect(record.textContent).toContain(label);
    const inspect = findControl(record, "Raw JSONL record");
    await act(async () => inspect.click());
    expect(JSON.parse(record.querySelector(".cm-content")!.textContent!)).toEqual(JSON.parse(raw));
  }
});

it("keeps unsupported payload fields and envelopes in source inspection", async () => {
  const records = [
    {
      parsed: {
        type: "response_item",
        payload: {
          type: "future_response_item",
          message: "Do not render this guessed message as prose.",
          summary: "Do not render this guessed summary as prose.",
          output: "Do not render this guessed output as prose.",
        },
      },
      hiddenText: "Do not render this guessed",
    },
    {
      parsed: {
        type: "event_msg",
        payload: {
          type: "message",
          role: "assistant",
          content: [{ type: "output_text", text: "Do not infer Codex payload content from another envelope." }],
        },
      },
      hiddenText: "Do not infer Codex payload content from another envelope.",
    },
  ];
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    async listEvents() {
      return {
        data: records.map(({ parsed }, index) => ({
          ordinal: index + 1,
          parsed,
          kind: null,
          timestamp: null,
          raw_base64: btoa(JSON.stringify(parsed)),
        })),
        next_cursor: null,
      };
    },
  };
  const view = await renderViewer(api);
  for (const [index, { hiddenText }] of records.entries()) {
    const row = view.querySelector<HTMLElement>(`[data-event-ordinal="${index + 1}"]`)!;
    expect(row.textContent).not.toContain(hiddenText);
    await act(async () => findControl(row, "Raw JSONL record").click());
    expect(row.textContent).toContain(hiddenText);
  }
});

it("renders Claude attachments as individually expandable widgets", async () => {
  const view = await renderViewer(sessionFixtureApi, "/sessions/claude-attachments-fixture");
  expect(view.textContent).not.toContain("fixture hook completed");
  await act(async () => findControl(view, "2 attachments").click());
  const attachments = view.querySelectorAll<HTMLElement>('[data-activity-step="attachment"]');
  expect(attachments).toHaveLength(2);
  expect(attachments[0].textContent).toContain("Attachment · hook success");
  expect(attachments[1].textContent).toContain("/fixture/config.ts");
  expect(view.textContent).not.toContain("export const enabled");
  await act(async () => findControl(attachments[1], "Attachment · edited text file").click());
  expect(attachments[1].textContent).toContain("export const enabled = true;");
  await act(async () => findControl(attachments[0], "Attachment · hook success").click());
  expect(attachments[0].textContent).toContain("fixture hook completed");
  await act(async () => findControl(attachments[1], "Raw JSONL record").click());
  expect(attachments[1].querySelector(".archive-raw-record .cm-content")?.textContent).toContain(
    '"type": "attachment"'
  );
});

it("pairs multiple Claude tool blocks and leaves mixed-message prose visible", async () => {
  const view = await renderViewer(sessionFixtureApi, "/sessions/claude-work-fixture");
  expect(view.textContent).toContain("The captured check failed. I'll inspect its configuration.");
  expect(view.textContent).toContain("Use the captured data only.");
  expect(view.textContent).not.toContain("The captured test could not find");
  await act(async () => findControl(view, "2 tool calls, 1 reasoning step, 1 attachment").click());
  const tools = view.querySelectorAll<HTMLElement>('[data-activity-step="tool"]');
  expect(tools).toHaveLength(3);
  const read = [...tools].find((tool) => tool.textContent?.includes("README.md"))!;
  const failed = [...tools].find((tool) => tool.textContent?.includes("check-fixture"))!;
  await act(async () => findControl(read, "Read").click());
  expect(read.textContent).toContain("The fixture README documents the required setting.");
  expect(failed.textContent).not.toContain("The captured test could not find");
  await act(async () => findControl(failed, "Bash").click());
  expect(failed.textContent).toContain("The captured test could not find the required setting.");
  await act(async () => findControl(read, "Raw JSONL record").click());
  const raw = document.getElementById(findControl(read, "Raw JSONL record").getAttribute("aria-controls")!)!;
  expect(raw.querySelectorAll('[role="region"][aria-label="Raw JSONL record"]')).toHaveLength(2);
  expect(raw.textContent).toContain('"id": "read-doc"');
  expect(raw.textContent).toContain('"tool_use_id": "read-doc"');
});

it("retains the selected Claude result block when prepend supplies multiple calls", async () => {
  const api: SessionBrowserApi = {
    ...sessionFixtureApi,
    async listEvents(sessionId, versionId, cursor, signal) {
      const page = await sessionFixtureApi.listEvents(sessionId, versionId, undefined, signal);
      return cursor === undefined
        ? { data: page.data.filter((record) => record.ordinal >= 5), next_cursor: 5 }
        : { data: page.data.filter((record) => record.ordinal < cursor), next_cursor: null };
    },
  };
  const view = await renderViewer(api, "/sessions/claude-work-fixture");
  await act(async () => findControl(view, "2 tool results").click());
  const result = [...view.querySelectorAll<HTMLElement>('[data-activity-step="tool"]')].find((tool) =>
    tool.textContent?.includes("README")
  )!;
  await act(async () => findControl(result, "Tool result").click());
  expect(result.textContent).toContain("The call is outside the loaded records");
  await scrollToEarlierRecords(view);
  const paired = [...view.querySelectorAll<HTMLElement>('[data-activity-step="tool"]')].find((tool) =>
    tool.textContent?.includes("README.md")
  )!;
  expect(findControl(paired, "Read").getAttribute("aria-expanded")).toBe("true");
  expect(paired.textContent).toContain("The fixture README documents the required setting.");
  expect(paired.textContent).not.toContain("The call is outside the loaded records");
});
