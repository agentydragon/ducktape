import { expect } from "playwright/test";
import type { Page, Locator } from "playwright";
import { vi } from "vitest";
import type { JsonObject, JsonValue } from "@bufbuild/protobuf";
import { visual, mobile, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type { ActionControls } from "./visual_harness";

declare global {
  interface Window {
    actionGallery: ActionControls;
  }
}
export interface Example {
  name: string;
  arguments: JsonObject;
  result: JsonValue;
  resultText: string;
  compactCardExpands?: boolean;
  livePreview?: [string, JsonObject, string];
  mcpText?: string;
  wireResult?: JsonObject;
}
const CALENDAR_ID = "facilities@example.test";
const CALENDAR_NAME = "Facilities calendar";
const CALENDAR_RECORDED_NAME = "Facilities schedule";
const CALENDAR_URL = "https://calendar.google.com/calendar?cid=ZmFjaWxpdGllc0BleGFtcGxlLnRlc3Q";
const CALENDAR_LOCAL_RANGE = "Mon, Nov 23, 2026 · 5:00 PM – 5:30 PM";
const EXAMPLE_ENVIRONMENT = { name: "review-box", uid: "environment-1" };
const EXAMPLE_SESSION = "81000000-0000-4000-8000-000000000001";
const COMPACT_SCOPED_READS: Record<string, string[]> = {
  "environments.list": ["Up to 12 environments"],
  "environments.get": ["UID environment-1"],
  "tana.read_node": ["Plan review", "Include descendants"],
  "tana.get_children": ["Direct children of Plan review"],
  "tana.list_workspaces": ["List loaded Tana workspaces"],
  "tana.list_tags": ["Product workspace and linked workspaces"],
  "sessions.get_session": ["81000000-0000-4000-8000-000000000001"],
  "sessions.list_sessions": ["Up to 20 Sessions"],
  "history.list_session_turns": ["81000000-0000-4000-8000-000000000001", "Up to 20 turns before turn turn-9"],
  "history.wait_for_turn": ["81000000-0000-4000-8000-000000000001", "Wait up to 15 seconds", "After cursor 12"],
};
const TANA_READ_LIMITS: Record<string, string> = {
  "tana.read_node": "Up to 2 levels of descendants",
  "tana.get_children": "Up to 1 direct child, after the first 1",
  "tana.list_tags": "Up to 25 tags",
};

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
    if (example.group === "google_calendar") {
      await expect(link).toHaveAttribute("href", CALENDAR_URL);
      await expect(surface.getByText(CALENDAR_ID, { exact: true })).toHaveCount(0);
    }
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
  presentationContract: string = contract(group, name)
): Promise<void> {
  const mcp = !["environments", "history", "sandbox", "sessions"].includes(group);
  const sidebar = (width === mobile.width ? width : 240) - 16;
  const detail = width - (width === mobile.width ? 0 : 240) - 32;
  const input = { action: { group, name, presentationContract }, args, result, summaries, sidebar, detail, mcp };
  await page.evaluate((serialized) => {
    const { action, args, result, summaries, sidebar, detail, mcp } = JSON.parse(serialized) as typeof input;
    const controls = window.actionGallery;
    controls.showActionReceipt(action, args, result);
    controls.showActionPreview(action, args, summaries);
    controls.mountActionPresentations(sidebar, detail, mcp);
  }, JSON.stringify(input));
  await expect(page.locator("[data-action-visual=sidebar]")).toBeAttached();
}

export function presentations(group: string, examples: Example[]): void {
  vi.setConfig({ testTimeout: 90000 });
  const keys = examples.map(({ name }) =>
    contract(group, name) ? "contract:" + contract(group, name) : group + "." + name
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
      const gmailLabeledRead = ["gmail.messages_get", "gmail.threads_get"].includes(example.key);
      let summaries: JsonObject | null = null;
      if (example.livePreview) {
        const [route, payload] = example.livePreview;
        summaries = { [route]: shellContract ? { preview: payload } : payload };
      }
      if (group === "grocy_sf" && !summaries) summaries = { "grocy-reference-summaries": { references: [] } };
      if (example.key === "github.push_files") summaries = { "github-push-files-preview": {} };
      if (gmailLabeledRead)
        summaries = { "gmail-resource-summaries": { labels: [{ id: "Label_19", title: "Deployments/Reviewed" }] } };
      const mcp = !["environments", "history", "sandbox", "sessions"].includes(group);
      await mountExample(
        page,
        viewport.width,
        group,
        item.name,
        item.arguments,
        mcp ? wireResult(item) : item.result,
        summaries,
        contract(group, item.name) || shellContract
      );
      const sidebar = page.locator("[data-action-visual=sidebar]");
      const approve = sidebar.getByRole("button", { name: "Approve ", exact: false });
      const deny = sidebar.getByRole("button", { name: "Deny ", exact: false });
      const disclosure = sidebar.getByRole("button", { name: "Expand ", exact: false });
      const collapse = sidebar.getByRole("button", { name: "Collapse ", exact: false });
      await sidebar.scrollIntoViewIfNeeded();
      await expect(sidebar.locator(".agentplane-actions-sidebar-name")).toBeVisible();
      await expect(sidebar.getByText("Details shown as recorded data", { exact: true })).toHaveCount(0);
      if (example.key === "google_calendar.delete_event") {
        await expect(sidebar).toContainText("Facilities coordination");
        await expect(sidebar).toContainText("Only this occurrence");
      } else {
        if (example.key === "google_calendar.update_event") {
          await expect(sidebar).toContainText("Facilities calendar");
          await expect(sidebar).toContainText("Changes: title, location, attendees, reminders");
          await expect(sidebar).not.toContainText("Entire recurring series");
          await expect(sidebar).not.toContainText("Remove all attendees");
        } else {
          if (example.key === "google_calendar.list_events") {
            await expect(sidebar).toContainText(CALENDAR_NAME);
            await expect(sidebar).toContainText(CALENDAR_ID);
            await expect(sidebar).not.toContainText("Ending after");
            await expect(approve).toBeVisible();
          } else {
            if (example.key === "grocy_sf.shopping_list_item_edit") {
              await expect(sidebar).toContainText("Kefir");
              await expect(sidebar).toContainText("Mark done · Clear note");
            } else {
              if (example.key === "grocy_sf.shopping_list_items_add") {
                await expect(sidebar).toContainText("2 stock units of Kefir for Weekly groceries");
                await expect(sidebar).toContainText("Note · Plain");
              } else {
                if (["tana.check_node", "tana.uncheck_node"].includes(example.key)) {
                  await expect(sidebar).toContainText("Plan review");
                  await expect(sidebar).toContainText("Syncs the mapped field if configured");
                } else {
                  if (example.key === "tana.tag") {
                    await expect(sidebar).toContainText("Add Task to Plan review");
                  } else {
                    if (example.key === "tana.move_node") {
                      await expect(sidebar).toContainText("Draft notes");
                      await expect(sidebar).toContainText("Website project");
                    } else {
                      if (example.key === "tana.get_tag_schema") {
                        const tag = sidebar.getByRole("link", { name: "Task", exact: true });
                        await expect(tag).toHaveAttribute("href", "https://app.tana.inc?nodeid=tag-1");
                        await expect(sidebar).not.toContainText("Include inherited fields");
                        await expect(sidebar).not.toContainText("Include edit instructions");
                        await expect(approve).toBeVisible();
                        await expect(deny).toBeVisible();
                      } else {
                        if (example.key === "kubernetes_admin.pods_run") {
                          await expect(sidebar).toContainText("Expose TCP port 8080 through a ClusterIP Service.");
                          await expect(sidebar).not.toContainText("OpenShift Route");
                        } else {
                          if (example.key === "gmail.threads_modify_labels") {
                            const thread = sidebar.getByRole("link", { name: "Deployment review", exact: true });
                            await expect(thread).toHaveAttribute(
                              "href",
                              "https://mail.google.com/mail/u/0/#all/thread-123"
                            );
                            await expect(sidebar).toContainText("Reviewed");
                            await expect(sidebar).toContainText("Needs review");
                            await expect(sidebar).not.toContainText("Creates missing labels");
                          } else {
                            if (example.key === "github.issue_write") {
                              const issue = sidebar.getByRole("link", { name: "example/service#7", exact: true });
                              await expect(issue).toHaveAttribute(
                                "href",
                                "https://github.com/example/service/issues/7"
                              );
                              await expect(sidebar).toContainText("Edit issue fields Priority");
                              await expect(approve).toHaveCount(0);
                            }
                          }
                        }
                      }
                    }
                  }
                }
              }
            }
          }
        }
      }
      if (["gmail.threads_modify_labels", "grocy_sf.products_edit"].includes(example.key)) {
        await expect(approve).toHaveCount(0);
      }
      if (
        [
          "grocy_sf.locations_create",
          "grocy_sf.product_groups_create",
          "grocy_sf.quantity_units_create",
          "grocy_sf.shopping_lists_create",
          "grocy_sf.shopping_list_item_edit",
          "grocy_sf.shopping_list_items_add",
          "kubernetes_admin.pods_run",
          "kubernetes_admin.resources_scale",
          "tana.check_node",
          "tana.get_or_create_calendar_node",
          "tana.tag",
          "tana.uncheck_node",
        ].includes(example.key)
      ) {
        await expect(approve).toBeVisible();
      }
      if (example.key in COMPACT_SCOPED_READS) {
        for (const field of COMPACT_SCOPED_READS[example.key]) {
          await expect(sidebar).toContainText(field);
        }
        await expectLivePreview(sidebar, example);
        if (example.arguments.session_id === EXAMPLE_SESSION) {
          const session = sidebar.getByRole("link", { name: EXAMPLE_SESSION, exact: true });
          await expect(session).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
        }
        await expect(approve).toBeVisible();
        await expect(deny).toBeVisible();
      }
      const readLimit = TANA_READ_LIMITS[example.key];
      if (readLimit !== undefined) {
        await expect(sidebar).not.toContainText(readLimit);
      }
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
        if (example.key === "gmail.threads_modify_labels") {
          const thread = sidebar.getByRole("link", { name: "Deployment review", exact: true });
          const gmailUrl = "https://mail.google.com/mail/u/0/#all/thread-123";
          await page.context().route("https://mail.google.com/**", (route) => route.fulfill({ body: "Gmail fixture" }));
          await thread.focus();
          await expect(thread).toBeFocused();
          const popupInfo = page.waitForEvent("popup");
          if (viewport.width === mobile.width) {
            await thread.click();
          } else {
            await thread.press("Enter");
          }
          const popup = await popupInfo;
          await expect(popup).toHaveURL(gmailUrl);
          await popup.close();
          await expect(disclosure).toHaveAttribute("aria-expanded", "false");
          await disclosure.press("Enter");
          await expect(collapse).toHaveAttribute("aria-expanded", "true");
          await collapse.press("Enter");
        }
        await sidebar.locator(".agentplane-actions-sidebar-summary").click({ position: { x: 25, y: 8 } });
        await expectLivePreview(sidebar, example);
        if (example.key === "google_calendar.update_event") {
          const when = sidebar.getByRole("button", { name: CALENDAR_LOCAL_RANGE, exact: true });
          await when.hover();
          const tooltip = page.getByRole("tooltip");
          await expect(tooltip).toContainText("2026-11-23T09:00:00-08:00 · America/Los_Angeles");
          await page.mouse.move(0, 0);
          await expect(tooltip).toHaveCount(0);
          await sidebar.getByRole("link", { name: "Facilities coordination", exact: true }).focus();
          await page.keyboard.press("Tab");
          await expect(when).toBeFocused();
          await expect(tooltip).toContainText("2026-11-23T09:30:00-08:00 · America/Los_Angeles");
          await when.click();
          await expect(tooltip).toBeVisible();
          await sidebar.locator(".agentplane-actions-sidebar-expand").focus();
        }
        if (example.key === "google_calendar.update_event") {
          await expect(sidebar).toContainText("Entire recurring series");
          await expect(sidebar).toContainText("Remove all attendees");
        }
        if (["gmail.threads_modify_labels", "grocy_sf.products_edit"].includes(example.key)) {
          await expect(approve).toBeVisible();
        } else {
          if (readLimit !== undefined) {
            await expect(sidebar).toContainText(readLimit);
            await expect(approve).toBeVisible();
          } else {
            if (example.key === "google_calendar.list_events") {
              await expect(sidebar).toContainText("Ending after");
              await expect(sidebar).toContainText("Starting before");
            } else {
              if (example.key === "github.push_files") {
                await expect(sidebar.getByText("Comparison unavailable. Files show proposed contents.")).toBeVisible();
              } else {
                if (example.key === "tana.get_tag_schema") {
                  await expect(sidebar).toContainText("Include inherited fields");
                  await expect(sidebar).toContainText("Include edit instructions");
                  await expect(approve).toBeVisible();
                } else {
                  if (example.key === "github.issue_write") {
                    await expect(sidebar).toContainText("Priority P1");
                    await expect(sidebar).toContainText("Decisions require full review.");
                  }
                }
              }
            }
          }
        }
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
      await expect(pending).toContainText("Check the exact call before approving.");
      await expectLivePreview(pending, example);
      if (example.key === "sessions.change_model") {
        await expect(pending).toContainText(EXAMPLE_ENVIRONMENT.name);
        await expect(pending).toContainText(`Sandbox UID ${EXAMPLE_ENVIRONMENT.uid}`);
        await expect(pending).toContainText(`Use ${example.arguments.model} for future turns`);
      } else {
        if (example.key === "sessions.change_reasoning_effort") {
          await expect(pending).toContainText(EXAMPLE_ENVIRONMENT.name);
          await expect(pending).toContainText(`Sandbox UID ${EXAMPLE_ENVIRONMENT.uid}`);
          await expect(pending).toContainText(`Set reasoning effort to ${example.arguments.effort} for future turns`);
        }
      }
      if (["sessions.change_model", "sessions.change_reasoning_effort"].includes(example.key)) {
        const sessionLink = pending.getByRole("link", { name: "Open Session", exact: true });
        await expect(sessionLink).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
      }
      await expect(pending.getByText("Details shown as recorded data", { exact: true })).toHaveCount(0);
      if (example.key === "gmail.threads_modify_labels") {
        const subjectLink = pending.getByRole("link", { name: "Deployment review", exact: true });
        await expect(subjectLink).toHaveAttribute("href", "https://mail.google.com/mail/u/0/#all/thread-123");
        await expect(subjectLink).toHaveAttribute("target", "_blank");
      } else {
        if (example.key === "grocy_sf.products_edit") {
          await expect(pending).toContainText("Cupboard → Pantry");
          await expect(pending).toContainText("Keep dry → Clear");
        } else {
          if (example.key === "grocy_sf.shopping_list_item_edit") {
            await expect(pending).toContainText("Not done → Done");
          } else {
            if (example.key === "grocy_sf.shopping_list_items_remove") {
              await expect(pending).toContainText("Weekly groceries · 2 Bottle");
            } else {
              if (example.key === "tana.get_tag_schema") {
                await expect(pending).toContainText("Include inherited fields");
                await expect(pending).toContainText("Include edit instructions");
              } else {
                if (example.key === "tana.move_node") {
                  await expect(pending).toContainText(
                    "Move Draft notes to the start of Website project, keeping the source reference."
                  );
                  for (const [name, nodeId] of [
                    ["Draft notes", "draft"],
                    ["Website project", "website"],
                  ] as const) {
                    const nodeLink = pending.getByRole("link", { name, exact: true });
                    await expect(nodeLink).toHaveAttribute("href", `https://app.tana.inc?nodeid=${nodeId}`);
                    await expect(nodeLink).toHaveAttribute("target", "_blank");
                    await expect(pending.getByText(nodeId, { exact: true })).toHaveCount(0);
                  }
                }
              }
            }
          }
        }
      }
      if (example.key === "grocy_sf.products_merge") {
        await expect(pending.getByRole("link", { name: "Ground coffee", exact: true })).toHaveAttribute(
          "href",
          "https://grocy-sf.allegedly.works/product/16"
        );
        await expect(pending.getByRole("link", { name: "Product #15", exact: true })).toBeVisible();
      }
      if (example.key === "google_calendar.delete_event") {
        await expect(pending).toContainText("Only this occurrence");
        const eventLink = pending.getByRole("link", { name: "Facilities coordination", exact: true });
        await expect(eventLink).toHaveAttribute(
          "href",
          "https://calendar.google.com/calendar/event?eid=facilities-series_20261130T170000Z"
        );
      } else {
        if (example.key === "google_calendar.update_event") {
          await expect(pending).toContainText("Entire recurring series");
          await expect(pending).toContainText("Remove all attendees");
        }
      }
      await pending.evaluate((element) => element.scrollIntoView({ block: "end" }));
      await expect(pending.locator(".ui-code-block-placeholder")).toHaveCount(0);
      await capture("pending-detail", pending);
      if (example.key === "home_assistant.ha_config_set_automation") {
        await expect(pending.getByText("Study Lighting", { exact: false })).toBeVisible();
        const config = pending.getByRole("button", { name: "Show configuration", exact: true });
        await expect(config).toHaveAttribute("aria-expanded", "false");
        await config.click();
        await expect(pending.locator(".cm-editor").first()).toBeVisible();
      }
      const receipt = page.locator("[data-action-visual=receipt]");
      await expect(receipt).toBeVisible();
      await receipt.evaluate((element) => element.scrollIntoView({ block: "end" }));
      await expect(receipt).toContainText(example.resultText);
      if (gmailLabeledRead) {
        await expect(receipt).toContainText("Inbox, Deployments/Reviewed, Label_99");
        await expect(receipt).not.toContainText("Label_19");
      }
      if (example.key === "grocy_sf.products_edit") {
        await expect(receipt.getByRole("link", { name: "Rolled oats", exact: true })).toHaveAttribute(
          "href",
          "https://grocy-sf.allegedly.works/product/2"
        );
        await expect(receipt.getByText("Product #2", { exact: true })).toHaveCount(0);
      } else {
        if (example.key === "grocy_sf.shopping_list_item_edit") {
          await expect(receipt.getByRole("link", { name: "Kefir", exact: true })).toHaveAttribute(
            "href",
            "https://grocy-sf.allegedly.works/shoppinglistitem/52"
          );
          await expect(receipt.getByText("Shopping item #52", { exact: true })).toHaveCount(0);
        } else {
          if (example.key === "grocy_sf.shopping_list_items_remove") {
            await expect(receipt.getByText("Kefir · 2 Bottle", { exact: true })).toBeVisible();
            await expect(receipt.getByText("Shopping item #52", { exact: true })).toHaveCount(0);
          }
        }
      }
      if (example.key === "home_assistant.ha_get_state") {
        await expect(receipt.getByRole("link", { name: "Greenhouse temperature", exact: true })).toBeVisible();
        await expect(receipt.getByText("sensor.greenhouse_temperature", { exact: true })).toHaveCount(0);
      }
      if (example.key === "home_assistant.ha_get_entity") {
        await expect(receipt.getByRole("link", { name: "Greenhouse fan", exact: true })).toBeVisible();
        await expect(receipt.getByText("fan.greenhouse", { exact: true })).toHaveCount(0);
      }
      if (example.key === "sessions.list_sessions") {
        const sessionLink = receipt.getByRole("link", { name: EXAMPLE_SESSION, exact: true });
        await expect(sessionLink).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
      } else {
        if (["sessions.change_model", "sessions.change_reasoning_effort"].includes(example.key)) {
          const sessionLinks = receipt.getByRole("link", { name: "Open Session", exact: true });
          await expect(sessionLinks).toHaveCount(2);
          for (const index of Array.from({ length: 2 }, (_, index) => index)) {
            await expect(sessionLinks.nth(index)).toHaveAttribute("href", `/sessions/${EXAMPLE_SESSION}`);
          }
        }
      }
      if (!["google_calendar", "grocy_sf"].includes(example.group)) {
        await expectLivePreview(receipt, example);
      }
      if (example.key === "google_calendar.list_events") {
        const calendarLink = receipt.getByRole("link", { name: CALENDAR_RECORDED_NAME, exact: true });
        await expect(calendarLink).toHaveAttribute("href", CALENDAR_URL);
        await expect(calendarLink).toHaveCount(1);
        await expect(receipt.getByText(CALENDAR_ID, { exact: true })).toHaveCount(0);
      }
      if (["google_calendar.get_event", "google_calendar.update_event"].includes(example.key)) {
        await expect(receipt.getByText(String(example.arguments.event_id), { exact: true })).toHaveCount(0);
      }
      if (example.key === "tana.get_or_create_calendar_node") {
        const nodeLink = receipt.getByRole("link", { name: example.resultText });
        await expect(nodeLink).toHaveAttribute("href", "https://app.tana.inc?nodeid=calendar-week-42");
        await expect(receipt.getByText("calendar-week-42", { exact: true })).toHaveCount(0);
      } else {
        if (example.key === "tana.move_node") {
          const result = receipt.getByTestId("action-execution-outcome");
          const nodeLink = result.getByRole("link", { name: "Planning inbox" });
          await expect(nodeLink).toHaveAttribute("href", "https://app.tana.inc?nodeid=inbox");
          await expect(result.getByText("website", { exact: true })).toHaveCount(0);
        }
      }
      await expect(receipt.locator(".ui-code-block-placeholder")).toHaveCount(0);
      await expect(receipt.getByText("Details shown as recorded data", { exact: true })).toHaveCount(0);
      await receipt.evaluate((element) => element.scrollIntoView({ block: "end" }));
      await capture("detail-result", receipt);
      const history = page.locator("[data-action-visual=history]");
      const details = history.getByRole("button", { name: "Receipt details", exact: true });
      await expect(details).toHaveAttribute("aria-expanded", "false");
      await history.evaluate((element) => element.scrollIntoView({ block: "end" }));
      await capture("history", history);
      await details.click();
      await expect(details).toHaveAttribute("aria-expanded", "true");
      await history.evaluate((element) => element.scrollIntoView({ block: "end" }));
      await expect(history).toContainText(example.resultText);
      if (gmailLabeledRead) {
        await expect(history).toContainText("Inbox, Deployments/Reviewed, Label_99");
        await expect(history).not.toContainText("Label_19");
      }
      if (!["google_calendar", "grocy_sf"].includes(example.group)) {
        await expectLivePreview(history, example);
      }
      if (example.key === "google_calendar.list_events") {
        const calendarLink = history.getByRole("link", { name: CALENDAR_RECORDED_NAME, exact: true });
        await expect(calendarLink).toHaveAttribute("href", CALENDAR_URL);
        await expect(calendarLink).toHaveCount(1);
        await expect(history.getByText(CALENDAR_ID, { exact: true })).toHaveCount(0);
      }
      if (["google_calendar.get_event", "google_calendar.update_event"].includes(example.key)) {
        await expect(history.getByText(String(example.arguments.event_id), { exact: true })).toHaveCount(0);
      }
      await expect(history.locator(".ui-code-block-placeholder")).toHaveCount(0);
      await capture("history-expanded", history);
      if (gmailLabeledRead) {
        const rawSwitch = receipt.getByRole("switch", { name: "Raw", exact: true });
        await rawSwitch.press("Space");
        await expect(rawSwitch).toBeChecked();
        const rawResult = receipt.getByTestId("action-execution-outcome");
        if (example.name === "threads_get") {
          await rawResult.getByRole("button", { name: "Show more", exact: true }).click();
          await expect(rawResult.getByRole("button", { name: "Payload", exact: true })).toHaveAttribute(
            "aria-expanded",
            "true"
          );
          await rawResult.evaluate((element) => element.scrollIntoView({ block: "end" }));
        }
        await expect(rawResult).toContainText('"Label_19"');
        await expect(rawResult).toContainText('"Label_99"');
      }
      if (
        ["google_calendar.get_event", "google_calendar.update_event", "google_calendar.list_events"].includes(
          example.key
        )
      ) {
        const rawKey = example.name === "list_events" ? "calendar_id" : "event_id";
        for (const surface of [receipt, history] as const) {
          const rawSwitch = surface.getByRole("switch", { name: "Raw", exact: true });
          await rawSwitch.press("Space");
          await expect(rawSwitch).toBeChecked();
          await expect(surface).toContainText(`"${rawKey}": "${example.arguments[rawKey]}"`);
        }
      }
      if (example.key === "google_calendar.delete_event") {
        await expect(receipt.getByRole("link", { name: "Facilities coordination", exact: true })).toHaveCount(0);
        const rawSwitch = receipt.getByRole("switch", { name: "Raw", exact: true });
        await rawSwitch.press("Space");
        await expect(rawSwitch).toBeChecked();
        await expect(receipt).toContainText('"event_id": "facilities-series_20261130T170000Z"');
        await expect(receipt).toContainText(`"calendar_id": "${CALENDAR_ID}"`);
        await expect(receipt).toContainText('"content": []');
        await expect(receipt).toContainText('"result": null');
      } else {
        if (example.key === "grocy_sf.shopping_list_items_remove") {
          const rawSwitch = receipt.getByRole("switch", { name: "Raw", exact: true });
          await rawSwitch.press("Space");
          await expect(rawSwitch).toBeChecked();
          await expect(receipt).toContainText('"item_ids": [');
          await expect(receipt).toContainText('\\"item_id\\": 52');
        }
      }
    });
  }
}
