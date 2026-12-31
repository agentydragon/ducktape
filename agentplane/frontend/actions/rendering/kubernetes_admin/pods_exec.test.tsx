// @vitest-environment happy-dom
import { OperatorActionService } from "../../../../action_service/api/operator_action_service_pb";
import { rpcRoute } from "../../../testing/connect_fetch";
import { create } from "@bufbuild/protobuf";
import { type ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";

import { ActionIdentitySchema } from "../../../../action_service/api/action_service_pb";
import { CallToolResultView, type CallToolResult } from "../../call_tool_result";
import { installActionRpc, mount as mountWithRendering, shownCommand, toolResult } from "../../testing/harness";
import { ActionRendering } from "../dispatch";
import { kubernetesAdminPresentationGroup } from "./index";

const kubernetesAdminRendering = new ActionRendering(new Map([kubernetesAdminPresentationGroup]));

function mount(node: ReactNode): Promise<HTMLDivElement> {
  return mountWithRendering(node, kubernetesAdminRendering);
}

const PODS_EXEC = create(ActionIdentitySchema, { group: "kubernetes_admin", name: "pods_exec" });

/** The Pod exec result as the host draws it: the Action's own view, else the generic envelope view. */
async function drawDetailsResult(result: CallToolResult) {
  const custom = kubernetesAdminRendering.renderDetailsResult(PODS_EXEC, result);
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

/** The recorded argv, shown shell-quoted on one line because the saved call passed it a script. */
const SAVED_ARGV = "sh -c 'set -e; printf example; echo three'";

describe("Pod exec command layout", () => {
  const wrapped = {
    name: "web-0",
    namespace: "apps",
    container: "main",
    command: ["sh", "-c", "set -e; printf example; echo three"],
  };

  it("shows the service layout of the wrapped script with the interpreter that receives it", async () => {
    const positionalArguments = ["runner", "first line\nsecond line\n"];
    installActionRpc([
      rpcRoute(OperatorActionService.method.getShellCommandPreview, () => ({
        preview: {
          program: "sh -c",
          shellText: "set -e\nprintf example\necho three\n",
          changed: true,
          positionalArguments,
        },
      })),
    ]);
    const args = { ...wrapped, command: [...wrapped.command, ...positionalArguments] };
    const view = await mount(kubernetesAdminRendering.renderDetailsArguments(PODS_EXEC, args, "request-1", true));
    await vi.waitFor(() => expect(shownCommand(view)).toEqual(["set -e", "printf example", "echo three", ""]));
    expect(view.textContent).toContain("Formatted preview · sh -c");
    expect(view.textContent).not.toContain("first line");
    const toggle = [...view.querySelectorAll("button")].find(
      (button) => button.textContent === "2 positional arguments"
    );
    expect(toggle).toBeDefined();
    toggle?.click();
    await vi.waitFor(() => expect(view.textContent).toContain('"$1": "first line\\nsecond line\\n"'));
    expect(view.textContent).toContain('"$0": "runner"');
  });

  it("keeps the script lines and interpreter visible on a collapsed card for an aliased action", async () => {
    const args = { ...wrapped, command: ["sh", "-c", "set -e; printf example; echo three; echo four"] };
    installActionRpc([
      rpcRoute(OperatorActionService.method.getShellCommandPreview, () => ({
        preview: { program: "sh -c", shellText: "set -e\nprintf example\necho three\necho four\n", changed: true },
      })),
    ]);
    const alias = {
      ...PODS_EXEC,
      group: "pods-alias",
      name: "alternate_exec",
      presentationContract: "shell.pods_exec",
    };
    const view = await mount(kubernetesAdminRendering.renderPaneCollapsed(alias, args, "request-1"));
    await vi.waitFor(() => expect(view.textContent).toContain("Formatted preview · sh -c"));
    expect([...view.querySelectorAll("code")].map((code) => code.textContent)).toEqual([
      "sh -c",
      "set -e\nprintf example\necho three",
    ]);
    expect(view.textContent).toContain("… 1 more line");
    expect(view.querySelector(".cm-editor")).toBeNull();
  });

  it("shows the saved argv on one line when the service has no layout for the command", async () => {
    const preview = vi.fn(() => ({}));
    installActionRpc([rpcRoute(OperatorActionService.method.getShellCommandPreview, preview)]);
    const view = await mount(kubernetesAdminRendering.renderDetailsArguments(PODS_EXEC, wrapped, "request-1", true));
    await vi.waitFor(() => expect(preview).toHaveBeenCalledOnce());
    expect(shownCommand(view)).toEqual([SAVED_ARGV]);
    expect(view.textContent).not.toContain("Formatted preview");
  });
});
