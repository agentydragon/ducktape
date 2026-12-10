// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";

import { ActionIdentitySchema } from "../../../../../action_service/api/contracts/action_service_pb";
import { CallToolResultView, type CallToolResult } from "../../call_tool_result";
import { answerApi, mount, toolResult } from "../../testing/harness";
import { appActionRendering } from "../index";

const PODS_EXEC = create(ActionIdentitySchema, { group: "kubernetes_admin", name: "pods_exec" });

/** The Pod exec result as the host draws it: the Action's own view, else the generic envelope view. */
async function drawDetailsResult(result: CallToolResult) {
  const custom = appActionRendering.renderDetailsResult(PODS_EXEC, result);
  return mount(custom === undefined ? <CallToolResultView result={result} /> : custom);
}

describe("Pod exec result presentation", () => {
  it("uses the shared output view for one plain text block and preserves its final newline", async () => {
    const view = await drawDetailsResult(
      toolResult({ content: [{ type: "text", text: "row one\nrow two\n" }], isError: false })
    );
    expect(view.querySelector(".agentplane-output-label")?.textContent).toContain("Output · 2 lines");
    expect([...view.querySelectorAll(".ui-code-block .cm-line")].map((line) => line.textContent)).toEqual([
      "row one",
      "row two",
      "",
    ]);
    expect(view.textContent).not.toMatch(/stderr|exit code/i);
  });

  it("keeps distinct content in the generic result view", async () => {
    const view = await drawDetailsResult(
      toolResult({
        content: [
          { type: "text", text: "first stream" },
          { type: "text", text: "separate diagnostic" },
        ],
        isError: false,
      })
    );
    expect(view.querySelector(".agentplane-output-disclosure")).toBeNull();
    expect(view.textContent).toContain("first stream");
    expect(view.textContent).toContain("separate diagnostic");
  });

  it("keeps a structured result generic when another block adds distinct content", async () => {
    const view = await drawDetailsResult(
      toolResult({
        structuredContent: "first stream",
        content: [
          { type: "text", text: "first stream" },
          { type: "text", text: "separate diagnostic" },
        ],
        isError: false,
      })
    );
    expect(view.querySelector(".agentplane-output-disclosure")).toBeNull();
    expect(view.textContent).toContain("separate diagnostic");
  });
});
/** The command block as its lines read, with the trailing newline of a script kept as a last line. */
function shownCommand(view: HTMLElement): string[] {
  return [...view.querySelectorAll(".ui-code-block .cm-line")].map((line) => line.textContent ?? "");
}

/** The recorded argv, shown shell-quoted on one line because the saved call passed it a script. */
const SAVED_ARGV = "sh -c 'set -e; cp /etc/app/secrets.env /tmp/env; pg_dump app'";

describe("Pod exec command layout", () => {
  const wrapped = {
    name: "web-0",
    namespace: "apps",
    container: "main",
    command: ["sh", "-c", "set -e; cp /etc/app/secrets.env /tmp/env; pg_dump app"],
  };

  it("shows the service layout of the wrapped script with the interpreter that receives it", async () => {
    answerApi(({ path }) =>
      path.endsWith("/request-1/shell-command-preview")
        ? {
            preview: {
              program: "sh -c",
              shellText: "set -e\ncp /etc/app/secrets.env /tmp/env\npg_dump app\n",
              changed: true,
            },
          }
        : undefined
    );
    const view = await mount(appActionRendering.renderDetailsArguments(PODS_EXEC, wrapped, "request-1", true));
    await vi.waitFor(() =>
      expect(shownCommand(view)).toEqual(["set -e", "cp /etc/app/secrets.env /tmp/env", "pg_dump app", ""])
    );
    expect(view.textContent).toContain("runs as sh -c");
    expect(view.textContent).toContain("laid out for reading, the command runs as recorded");
  });

  it("shows the saved argv on one line when the service has no layout for the command", async () => {
    answerApi(() => undefined);
    const view = await mount(appActionRendering.renderDetailsArguments(PODS_EXEC, wrapped, "request-1", true));
    await vi.waitFor(() => expect(shownCommand(view).length).toBeGreaterThan(0));
    expect(shownCommand(view)).toEqual([SAVED_ARGV]);
    expect(view.textContent).not.toContain("laid out for reading");
  });
});
