import type { ActionRequestCopy } from "./visual_harness";
import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import type { JsonObject, JsonValue, MessageInitShape } from "@bufbuild/protobuf";
import type { UnaryMethod } from "../rpc";
import { protoJson } from "../testing/rpc_fixtures";
import { visual, mobile, waitForStable } from "../../../../testing/frontend_visual/visual_page";

// Groups the Action Service executes itself, whose results are their own JSON rather than an MCP CallToolResult.
const NATIVE_GROUPS = new Set([
  "actions",
  "egress_admin",
  "egress_rules",
  "environments",
  "history",
  "history_wait",
  "policy",
  "sessions",
  "threads",
]);

export interface Example {
  name: string;
  /** The full method a reflected RPC's receipts record, which keys its renderer. */
  rpcMethod?: string;
  arguments: JsonObject;
  result: JsonValue;
  resultText: string;
  compactCardExpands?: boolean;
  livePreview?: [string, JsonObject, string];
  mcpText?: string;
  wireResult?: JsonObject;

  checkPreview?(surface: Locator, link: Locator): Promise<void>;
  summaries?: JsonObject;
  compact?: string[];
  expanded?: string[];
  scopedRead?: boolean;
  approval?: "compact" | "expanded" | "review";
  pendingText?: string[];
  copy?: ActionRequestCopy;
  checkCompact?(sidebar: Locator): Promise<void>;
  beforeExpand?(sidebar: Locator, mobile: boolean): Promise<void>;
  checkExpanded?(sidebar: Locator): Promise<void>;
  checkPending?(pending: Locator, example: Example): Promise<void>;
  afterPending?(pending: Locator): Promise<void>;
  checkReceipt?(receipt: Locator, example: Example): Promise<void>;
  checkResult?(surface: Locator, example: Example): Promise<void>;
  resultDialog?: { trigger: string; title: string; detail: string };
  checkRaw?(receipt: Locator, history: Locator, example: Example): Promise<void>;
}
function contract(group: string, name: string): string {
  if (group === "grocy_sf") return "grocy." + name;
  return ["gmail", "github", "tana", "google_calendar"].includes(group) ? group + "." + name : "";
}

async function expectLivePreview(surface: Locator, example: Example & { group: string }) {
  if (!example.livePreview) return;
  const [, payload, label] = example.livePreview;
  if ("shellText" in payload)
    await expect(surface.locator(".cm-line").filter({ hasText: label }).first()).toBeVisible();
  else if ("workspace" in payload && !("nodes" in payload))
    await expect(surface.getByText(label).first()).toBeVisible();
  else {
    const link = surface.getByRole("link", { name: label, exact: true }).first();
    await expect(link).toBeVisible();
    await example.checkPreview?.(surface, link);
  }
}
function wireResult({ result, wireResult, mcpText }: Example): JsonValue {
  if (wireResult) return wireResult;
  if (result === null)
    return { content: [], structuredContent: { result: null }, _meta: { fastmcp: { wrap_result: true } } };
  return {
    content: [{ type: "text", text: mcpText ?? (typeof result === "string" ? result : JSON.stringify(result)) }],
    ...(typeof result === "object" && !Array.isArray(result) ? { structuredContent: result } : {}),
    isError: false,
  };
}
export async function mountExample(
  page: Page,
  width: number,
  group: string,
  name: string,
  args: JsonObject,
  result: JsonValue,
  summaries: JsonObject | null,
  presentationContract: string = contract(group, name),
  rpcMethod?: string,
  copy?: ActionRequestCopy
): Promise<void> {
  const mcp = !NATIVE_GROUPS.has(group);
  const sidebar = (width === mobile.width ? width : 240) - 16;
  const detail = width - (width === mobile.width ? 0 : 240) - 32;
  const input = {
    action: { group, name, presentationContract, rpcMethod },
    args,
    result,
    summaries,
    copy,
    sidebar,
    detail,
    mcp,
  };
  await page.evaluate((serialized) => {
    const { action, args, result, summaries, copy, sidebar, detail, mcp } = JSON.parse(serialized) as typeof input;
    const controls = window.actionGallery;
    controls.showActionReceipt(action, args, result);
    controls.showActionPreview(action, args, summaries, copy);
    controls.mountActionPresentations(sidebar, detail, mcp);
  }, JSON.stringify(input));
  await expect(page.locator("[data-action-visual=sidebar]")).toBeAttached();
}

/** An example of a native RPC Action, with its arguments and result built from the RPC's messages. */
export function rpcExample<M extends UnaryMethod>(
  method: M,
  example: Omit<Example, "name" | "arguments" | "result"> & {
    arguments: MessageInitShape<M["input"]>;
    result: MessageInitShape<M["output"]>;
  }
): Example {
  return {
    ...example,
    name: method.name,
    rpcMethod: `/${method.parent.typeName}/${method.name}`,
    arguments: protoJson<M["input"]>(method.input, example.arguments),
    result: protoJson<M["output"]>(method.output, example.result),
  };
}

export function presentations(group: string, examples: Example[]): void {
  vi.setConfig({ testTimeout: 90000 });
  const keys = examples.map(({ name, rpcMethod }) =>
    rpcMethod
      ? rpcMethod.slice(0, rpcMethod.lastIndexOf("/")) + "." + name
      : contract(group, name)
        ? "contract:" + contract(group, name)
        : group + "." + name
  );
  for (const item of examples) {
    const example = { ...item, group, key: group + "." + item.name };
    visual("test_action_presentations[" + example.key + "]", "both", async (page, screenshot, viewport) => {
      const capture = (checkpoint: string, target: Locator) =>
        screenshot({
          checkpoint,
          target,
          label: [example.key, viewport.width === mobile.width ? "mobile" : "desktop", checkpoint].join(" · "),
        });
      const registered = await page.evaluate(() => window.actionGallery.actionRendererKeys());
      expect(new Set(keys).size).toBe(keys.length);
      expect(keys.slice().sort()).toEqual(registered.sort());
      const shellContract =
        example.key === "ssh.exec"
          ? "shell.ssh_exec"
          : example.key === "kubernetes_admin.pods_exec"
            ? "shell.pods_exec"
            : "";
      let summaries: JsonObject | null = null;
      if (example.livePreview) {
        const [route, payload] = example.livePreview;
        summaries = { [route]: shellContract ? { preview: payload } : payload };
      }
      if (group === "grocy_sf" && !summaries) summaries = { "grocy-reference-summaries": { references: [] } };
      if (example.summaries) summaries = example.summaries;
      const mcp = !NATIVE_GROUPS.has(group);
      await mountExample(
        page,
        viewport.width,
        group,
        item.name,
        item.arguments,
        mcp ? wireResult(item) : item.result,
        summaries,
        contract(group, item.name) || shellContract,
        item.rpcMethod,
        item.copy
      );
      const sidebar = page.locator("[data-action-visual=sidebar]");
      const approve = sidebar.getByRole("button", { name: "Approve ", exact: false });
      const deny = sidebar.getByRole("button", { name: "Deny ", exact: false });
      const disclosure = sidebar.getByRole("button", { name: "Expand ", exact: false });
      await sidebar.scrollIntoViewIfNeeded();
      await expect(sidebar.locator(".agentplane-actions-sidebar-name")).toBeVisible();
      await expect(sidebar.getByText("Details shown as recorded data", { exact: true })).toHaveCount(0);

      for (const field of example.compact ?? []) await expect(sidebar).toContainText(field);
      for (const field of example.expanded ?? []) await expect(sidebar).not.toContainText(field);
      if (example.approval === "compact") await expect(approve).toBeVisible();
      else if (example.approval) await expect(approve).toHaveCount(0);
      if (example.scopedRead) {
        await expectLivePreview(sidebar, example);
        const session = example.arguments.session_id;
        // The gallery mounts no directory, so a Session is named by its short ID.
        if (typeof session === "string")
          await expect(sidebar.getByRole("link", { name: session.slice(0, 8), exact: true })).toHaveAttribute(
            "href",
            "/sessions/" + session
          );
        await expect(approve).toBeVisible();
        await expect(deny).toBeVisible();
      }
      await example.checkCompact?.(sidebar);
      if (shellContract && example.livePreview) {
        await expect(sidebar).toContainText("Formatted preview");
        const [, payload] = example.livePreview;
        const program = payload.program;
        if (typeof program === "string") {
          await expect(sidebar.getByText(program, { exact: true })).toBeVisible();
        }
        const lines = payload.shellText;
        if (typeof lines !== "string") throw new Error("Expected shellText");
        const firstLines = lines.split("\n").slice(0, 3).join("\n");
        await expect(sidebar.locator(".agentplane-actions-sidebar-summary code").last()).toHaveText(firstLines);
      }
      await capture("sidebar-collapsed", sidebar);
      if (example.compactCardExpands !== false) {
        await example.beforeExpand?.(sidebar, viewport.width === mobile.width);
        await sidebar.locator(".agentplane-actions-sidebar-summary").click({ position: { x: 25, y: 8 } });
        await expectLivePreview(sidebar, example);

        await example.checkExpanded?.(sidebar);
        for (const field of example.expanded ?? []) await expect(sidebar).toContainText(field);
        if (example.approval === "expanded" || (example.scopedRead && example.expanded))
          await expect(approve).toBeVisible();
        await expect(sidebar.getByText("Details shown as recorded data", { exact: true })).toHaveCount(0);
        await waitForStable(page);
        await expect(sidebar.locator(".ui-code-block-placeholder")).toHaveCount(0);
        await capture("sidebar-expanded", sidebar);
        await expect(sidebar.getByRole("link", { name: "Details", exact: true })).toBeVisible();
      } else {
        await expect(disclosure).toHaveCount(0);
        await expect(sidebar.getByRole("link", { name: "View details for ", exact: false })).toBeVisible();
      }
      const pending = page.locator("[data-action-visual=approval]");
      await pending.scrollIntoViewIfNeeded();
      await expect(pending.getByRole("button", { name: "Approve", exact: true })).toBeVisible();
      await expect(pending).toContainText(example.copy?.description ?? "Check the exact call before approving.");
      await expectLivePreview(pending, example);
      await expect(pending.getByText("Details shown as recorded data", { exact: true })).toHaveCount(0);

      for (const field of example.pendingText ?? []) await expect(pending).toContainText(field);
      await example.checkPending?.(pending, example);
      await pending.evaluate((element) => element.scrollIntoView({ block: "end" }));
      await expect(pending.locator(".ui-code-block-placeholder")).toHaveCount(0);
      await capture("pending-detail", pending);
      await example.afterPending?.(pending);
      const receipt = page.locator("[data-action-visual=receipt]");
      await expect(receipt).toBeVisible();
      await receipt.evaluate((element) => element.scrollIntoView({ block: "end" }));

      await checkResult(receipt, example);
      await example.checkReceipt?.(receipt, example);
      await expect(receipt.locator(".ui-code-block-placeholder")).toHaveCount(0);
      await expect(receipt.getByText("Details shown as recorded data", { exact: true })).toHaveCount(0);
      await receipt.evaluate((element) => element.scrollIntoView({ block: "end" }));
      await capture("detail-result", receipt);
      if (example.resultDialog) {
        const { trigger, title, detail } = example.resultDialog;
        await receipt.getByRole("button", { name: trigger }).click();
        const dialog = page.getByRole("dialog", { name: title });
        await expect(dialog.getByText(detail, { exact: false })).toBeVisible();
        await capture("result-rules", dialog);
        await dialog.getByRole("switch", { name: "Raw" }).press("Space");
        await expect(dialog.getByRole("region", { name: "Raw policy set" })).toContainText(detail);
        await capture("result-raw", dialog);
        await dialog.getByRole("button", { name: "Close policy set details" }).click();
      }
      const history = page.locator("[data-action-visual=history]");
      const details = history.getByRole("button", { name: "Receipt details", exact: true });
      await expect(details).toHaveAttribute("aria-expanded", "false");
      await history.evaluate((element) => element.scrollIntoView({ block: "end" }));
      await capture("history", history);
      await details.click();
      await expect(details).toHaveAttribute("aria-expanded", "true");
      await history.evaluate((element) => element.scrollIntoView({ block: "end" }));

      await checkResult(history, example);
      await expect(history.locator(".ui-code-block-placeholder")).toHaveCount(0);
      await capture("history-expanded", history);
      await example.checkRaw?.(receipt, history, example);
    });
  }
}

async function checkResult(surface: Locator, example: Example & { group: string }) {
  await expect(surface).toContainText(example.resultText);
  if (!["google_calendar", "grocy_sf"].includes(example.group)) await expectLivePreview(surface, example);
  await example.checkResult?.(surface, example);
}
