import type { Page, Locator } from "playwright";
import type { JsonObject, JsonValue } from "@bufbuild/protobuf";
import type { CardGallery } from "./card_visual";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { visual, mobile, waitForStable } from "../../../../testing/frontend_visual/visual_page";

vi.setConfig({ testTimeout: 90000 });
declare global {
  interface Window {
    cardGallery: CardGallery;
  }
}
function cardWidth(viewport: typeof mobile) {
  return viewport.width - (viewport.width === mobile.width ? 0 : 240) - 32;
}
async function mountReceipt(
  page: Page,
  viewport: typeof mobile,
  group: string,
  name: string,
  args: JsonObject,
  result: JsonValue,
  compact = true
) {
  const action = { group: group, name: name, presentationContract: group === "gmail" ? `gmail.${name}` : "" };
  const input = { width: cardWidth(viewport), action, args, result, compact };
  await page.evaluate((raw) => {
    const { width, action, args, result, compact } = JSON.parse(raw) as typeof input;
    window.cardGallery.mountReceipt(width, action, args, result, compact);
  }, JSON.stringify(input));
  const card = page.locator("[data-action-card]");
  if (compact) {
    const details = card.getByRole("button", { name: "Receipt details", exact: true });
    if ((await details.getAttribute("aria-expanded")) === "false") {
      await details.click();
    }
    await expect(details).toHaveAttribute("aria-expanded", "true");
    await page.mouse.move(0, 0);
  }
  return card;
}
async function openRawSwitches(page: Page) {
  const switches = page.locator("label").filter({ hasText: new RegExp("^Raw$") });
  await expect(switches.first()).toBeVisible();
  const count = await switches.count();
  expect(count > 0).toBeTruthy();
  for (const index of Array.from({ length: count }, (_, index) => index)) {
    await switches.nth(index).click();
  }
  await expect(page.locator('input[type="checkbox"]:checked').first()).toBeAttached();
}
async function inViewport(target: Locator) {
  await expect(target).toBeVisible();
  await expect(target).toBeInViewport({ ratio: 1 });
}
async function focus(page: Page, target: Locator) {
  await target.evaluate((element) => element.scrollIntoView({ block: "center", inline: "nearest" }));
  await waitForStable(page);
  await inViewport(target);
}
for (const [id0, name, args, result, visible] of [
  [
    "exec-timeout-truncated",
    "exec",
    { name: "timed-out-sandbox", script: 'echo "$HOME"', timeout_seconds: 1, max_output_bytes: 32 },
    {
      exit: { kind: "timed_out" },
      stdout: { truncated_text: "partial output", total_bytes: 256 },
      stderr: "deadline reached",
      duration_seconds: 1.01,
    },
    "Timed out",
  ],
  [
    "get-not-ready",
    "get",
    { name: "waiting-sandbox" },
    {
      name: "waiting-sandbox",
      template: "python",
      phase: "Pending",
      conditions: [
        { type: "Ready", status: "False", reason: "ContainersNotReady", message: "Waiting for container startup" },
      ],
      node_name: "worker-1",
      pod_ips: ["10.0.0.1"],
    },
    "ContainersNotReady",
  ],
  ["list-empty", "list", {}, { sandboxes: [] }, "No sandboxes."],
  [
    "dispose-absent",
    "dispose",
    { name: "absent-sandbox" },
    { name: "absent-sandbox", existed: false },
    "already absent",
  ],
] satisfies [string, string, JsonObject, JsonValue, string][]) {
  visual("test_sandbox_action_results" + "[" + id0 + "]", "both", async (page, capture, viewport) => {
    const card = await mountReceipt(page, viewport, "sandbox", name, args, result, false);
    await expect(page.getByText(visible, { exact: false })).toBeVisible();
    await capture({ target: card });
  });
}

visual("test_action_detail_ssh_raw_view", "both", async (page, capture, viewport) => {
  await page.evaluate((width) => window.cardGallery.mountSshApproval(width), cardWidth(viewport));
  const card = page.locator("[data-action-card]");
  await expect(card.getByText("restart the test backup service")).toBeVisible();
  await expect(page.getByText("Its last run stopped on a stale lock, which a restart clears.")).toBeVisible();
  await expect(page.getByRole("button", { name: new RegExp("ready-environment ·") })).toBeVisible();
  await expect(page.getByRole("button", { name: "Approve" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Deny" })).toBeVisible();
  await expect(page.getByText("Exact arguments", { exact: true })).toHaveCount(0);
  await capture({ target: card, checkpoint: `action_detail_ssh_pretty_${viewport.width}` });
  await openRawSwitches(page);
  await expect(page.getByRole("switch", { name: "Raw" })).toBeChecked();
  await expect(page.getByText("Exact arguments", { exact: true }).filter({ visible: true })).toBeVisible();
  await expect(page.getByText('"command": "systemctl --user restart test-backup.service')).toBeVisible();
  await capture({ target: card, checkpoint: `action_detail_ssh_raw_${viewport.width}` });
});

for (const kind of ["text", "json", "email", "manifest"] as const) {
  visual("test_long_action_text" + "[" + kind + "]", "both", async (page, capture, viewport) => {
    const lineCount = ["json", "manifest"].includes(kind) ? 32 : 48;
    const text = Array.from({ length: lineCount }, (_, index) => index)
      .map((index) => `Long action content line ${index + 1}`)
      .join("\n");
    let [group, name] = ["example_docs", "long_text"];
    let args: JsonObject = { lines: text.split("\n") };
    let result: JsonValue = { content: [{ type: "text", text: text }] };
    if (kind === "json") {
      result = { content: [], structuredContent: { lines: text.split("\n") } };
    } else {
      if (kind === "email") {
        [group, name] = ["gmail", "drafts_create"];
        args = { to: ["reader@example.com"], subject: "Long email body", body: text };
        result = { content: [], structuredContent: { id: "long-draft" } };
      } else {
        if (kind === "manifest") {
          [group, name] = ["kubernetes_admin", "resources_create_or_update"];
          args = {
            resource:
              "apiVersion: v1\nkind: ConfigMap\ndata:\n" +
              Array.from({ length: lineCount }, (_, index) => index)
                .map((index) => `  line${index}: Long manifest content`)
                .join("\n"),
          };
          result = { content: [] };
        }
      }
    }
    const card = await mountReceipt(page, viewport, group, name, args, result);
    await expect(page.getByText("Long action text", { exact: true })).toBeVisible();
    if (kind === "json") {
      await expect(page.getByText("Structured content", { exact: true })).toBeVisible();
    } else {
      if (kind === "manifest") {
        await expect(page.getByText("Apply ConfigMap", { exact: true })).toBeVisible();
      }
    }
    let block: Locator, expandLabel: string | RegExp, collapseLabel: string | RegExp;
    if (["text", "json"].includes(kind)) {
      block = page.getByTestId("action-execution-outcome").locator(".ui-clamped-block");
      expandLabel = "Show more";
      collapseLabel = "Payload";
    } else {
      if (kind === "email") {
        block = page.locator(".ui-clamped-block:has([data-operation-heading])").filter({ hasText: "Message body" });
        expandLabel = "Show more";
        collapseLabel = "Message body";
      } else {
        block = page.locator(".ui-clamped-block:has([data-operation-heading])").filter({ hasText: "Manifest" });
        expandLabel = new RegExp("Show all \\d+ lines");
        collapseLabel = new RegExp("^Manifest(?:$| ·)");
      }
    }
    await expect(block).toHaveCount(1);
    await expect(block).toBeVisible();
    await expect(block.locator('[data-clamped="true"]')).toBeVisible();
    await focus(page, block);
    await capture({ target: block });
    await block.getByRole("button", { name: expandLabel, exact: typeof expandLabel === "string" }).click();
    await expect(block).toHaveAttribute("data-expanded", "true");
    await expect(block.locator('[data-clamped="true"]')).toHaveCount(0);
    await focus(page, block);
    const lastLine =
      kind === "manifest" ? `line${lineCount - 1}: Long manifest content` : `Long action content line ${lineCount}`;
    const lines = block.locator(".cm-line");
    await expect(lines.filter({ hasText: lastLine })).toBeInViewport();
    const collapse = block.getByRole("button", { name: collapseLabel, exact: typeof collapseLabel === "string" });
    const heading = await collapse.boundingBox();
    const first = await lines.first().boundingBox();
    if (!heading) throw new Error("Missing heading");
    if (!first) throw new Error("Missing first");
    expect(first.y >= heading.y + heading.height - 1).toBeTruthy();
    await capture({ target: block, checkpoint: "expanded" });
    await collapse.click();
    await expect(block).toHaveAttribute("data-expanded", "false");
    if (kind === "email") {
      await openRawSwitches(page);
      await expect(page.getByText("Exact arguments", { exact: true }).filter({ visible: true })).toBeVisible();
      await expect(page.locator('[data-clamped="true"]').first()).toBeVisible();
      await capture({ target: card, checkpoint: "raw" });
    }
  });
}

visual("test_kubernetes_applied_manifest_receipt", "both", async (page, capture, viewport) => {
  const card = await mountReceipt(
    page,
    viewport,
    "kubernetes_admin",
    "resources_create_or_update",
    { resource: "{apiVersion: v1, kind: ConfigMap, metadata: {name: settings, namespace: apps}, data: {mode: safe}}" },
    {
      content: [
        {
          type: "text",
          text: "- apiVersion: v1\n  kind: ConfigMap\n  metadata:\n    name: settings\n    namespace: apps\n  data:\n    mode: safe\n- apiVersion: v1\n  kind: Secret\n  metadata:\n    name: token\n    namespace: apps\n",
        },
      ],
      isError: false,
    }
  );
  await expect(page.getByText("Apply ConfigMap apps/settings", { exact: true })).toBeVisible();
  await expect(page.locator('[data-operation-heading="Manifest · ConfigMap apps/settings"]:visible')).toBeVisible();
  const receipt = page.getByRole("region", { name: "Receipt details" });
  await expect(receipt.getByText("ConfigMap apps/settings", { exact: true })).toBeVisible();
  await expect(receipt.getByText("Secret apps/token", { exact: true })).toBeVisible();
  await receipt.getByRole("button", { name: "Resource YAML" }).click();
  await expect(receipt.locator(".cm-editor").last()).toBeVisible();
  await capture({ target: card });
});

visual("test_kubernetes_yaml_result_receipt", "both", async (page, capture, viewport) => {
  const resource = {
    apiVersion: "v1",
    kind: "ConfigMap",
    metadata: { name: "settings", namespace: "apps" },
    data: { mode: "safe" },
  };
  const card = await mountReceipt(
    page,
    viewport,
    "kubernetes_admin",
    "resources_get",
    { apiVersion: "v1", kind: "ConfigMap", name: "settings", namespace: "apps" },
    {
      content: [
        {
          type: "text",
          text: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: apps\ndata:\n  mode: safe",
        },
      ],
      structuredContent: resource,
      isError: false,
    }
  );
  const receipt = page.getByRole("region", { name: "Receipt details" });
  await expect(receipt.getByText("ConfigMap apps/settings", { exact: true })).toHaveCount(1);
  await receipt.getByRole("button", { name: "Resource YAML" }).click();
  await expect(receipt.locator(".cm-editor")).toBeVisible();
  await expect(page.getByText("Structured content", { exact: true })).toHaveCount(0);
  await capture({ target: card });
});

visual("test_kubernetes_delete_success_receipt", "both", async (page, capture, viewport) => {
  const card = await mountReceipt(
    page,
    viewport,
    "kubernetes_admin",
    "resources_delete",
    { apiVersion: "v1", kind: "Pod", name: "web-0", namespace: "apps" },
    { content: [{ type: "text", text: "Resource deleted successfully" }], isError: false }
  );
  await expect(page.getByText("Delete Pod apps/web-0", { exact: true })).toBeVisible();
  await expect(page.getByText("Deletion accepted", { exact: true })).toBeVisible();
  await expect(page.getByText("Result", { exact: true })).toHaveCount(0);
  await capture({ target: card });
});

visual("test_kubernetes_pods_delete_success_receipt", "both", async (page, capture, viewport) => {
  const card = await mountReceipt(
    page,
    viewport,
    "kubernetes_admin",
    "pods_delete",
    { name: "web-0", namespace: "apps" },
    { content: [{ type: "text", text: "Pod deleted successfully" }], isError: false }
  );
  await expect(page.getByText("Delete Pod apps/web-0", { exact: true })).toBeVisible();
  await expect(page.getByText("Deletion accepted", { exact: true })).toBeVisible();
  await expect(page.getByText("Result", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Exact arguments", { exact: true })).toHaveCount(0);
  await expect(page.getByText("matching Services and OpenShift Routes", { exact: false })).toBeVisible();
  await capture({ target: card, checkpoint: `pods_delete_pretty_${viewport.width}` });
  await openRawSwitches(page);
  await expect(page.getByText("Exact arguments", { exact: true }).filter({ visible: true })).toBeVisible();
  await expect(page.getByText('"name": "web-0"', { exact: false })).toBeVisible();
  await expect(page.getByText('"Pod deleted successfully"', { exact: false })).toBeVisible();
  await capture({ target: card, checkpoint: `pods_delete_raw_${viewport.width}` });
});

visual("test_kubernetes_pods_delete_error_receipt", "both", async (page, capture, viewport) => {
  const card = await mountReceipt(
    page,
    viewport,
    "kubernetes_admin",
    "pods_delete",
    { name: "web-0", namespace: "apps" },
    { content: [{ type: "text", text: "Pod deleted successfully" }], isError: true }
  );
  await expect(page.getByText("Delete Pod apps/web-0", { exact: true })).toBeVisible();
  await expect(page.getByText("Tool error", { exact: true }).first()).toBeVisible();
  await expect(page.getByText("Deletion accepted", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Result", { exact: true })).toBeVisible();
  await expect(page.getByText("Pod deleted successfully", { exact: true })).toBeVisible();
  await capture({ target: card });
});
