import type { Locator, Page } from "playwright";
import { expect } from "playwright/test";
import { vi } from "vitest";
import { desktop, visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import type * as Controls from "./action_presentation_controls";

declare global {
  interface Window {
    presentation: typeof Controls;
  }
}
vi.setConfig({ testTimeout: 60000 });

type Example = { group: string; name: string; args: Record<string, string | number | boolean | string[]> };
const completeCards = new Set([
  "kubernetes_admin.resources_list",
  "kubernetes_admin.pods_get",
  "grocy_sf.products_list",
  "grocy_sf.quantity_units_list",
  "sandbox.create",
  "sandbox.get",
  "sandbox.dispose",
  "sandbox.list",
  "tana.get_or_create_calendar_node",
]);

async function preview(page: Page, { group, name, args }: Example) {
  const key = group + "." + name;
  const presentationContract =
    group === "grocy_sf" ? "grocy." + name : ["gmail", "github", "tana", "google_calendar"].includes(group) ? key : "";
  const reply = key === "gmail.drafts_create" && "thread_id" in args;
  const summaries = reply
    ? { "gmail-thread-summaries": { threads: [{ threadId: "existing-thread-123", subject: "Rollout planning" }] } }
    : null;
  await page.evaluate(
    ({ action, args, summaries }) => {
      window.presentation.showActionPreview(action, args, summaries);
      window.presentation.mountSession("idle");
    },
    { action: { group, name, presentationContract }, args, summaries }
  );
  if (page.viewportSize()!.width < 600) await page.getByRole("button", { name: "Toggle navigation" }).click();
  const section = page.locator(".agentplane-actions-sidebar");
  const title =
    key === "kubernetes_admin.pods_list_in_namespace"
      ? "inspect running demo pods"
      : "review " + name.replaceAll("_", " ");
  return {
    section,
    title,
    key,
    reply,
    disclosure: section.getByRole("button", { name: "Expand " + title }),
    collapsed: section.locator(".agentplane-actions-sidebar-collapsed-preview"),
    opened: section.locator(".agentplane-actions-sidebar-preview"),
    label: section.locator(".agentplane-actions-sidebar-name"),
    details: section.getByRole("link", { name: "View details for " + title }),
  };
}

async function decisions(section: Locator, title: string) {
  for (const verb of ["Approve", "Deny"])
    await expect(section.getByRole("button", { name: verb + " " + title })).toBeVisible();
}

const layouts: (Example & { id: string; visible: string[]; overview: string })[] = [
  {
    group: "kubernetes_admin",
    name: "pods_list_in_namespace",
    args: {
      namespace: "test-namespace-nnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnn",
      labelSelector: "app=demo-dddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
      fieldSelector: "status.phase=Running,xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
    },
    visible: ["test-namespace-", "label selector", "status.phase=Running"],
    overview: "List pods in namespace",
    id: "long-target-and-selectors",
  },
  {
    group: "gmail",
    name: "threads_list",
    args: {
      q: "from:deployments@example.com query-query-query-query-query-query-query-query-query-query-query-query-",
      maxResults: 23,
    },
    visible: ["Up to 23 threads", "from:deployments@example.com"],
    overview: "from:deployments@example.com",
    id: "gmail-query-limit",
  },
  {
    group: "kubernetes_admin",
    name: "pods_log",
    args: {
      name: "api-pod-pod-pod-pod-pod-pod-pod-pod-pod-pod-pod-pod-",
      namespace: "apps",
      container: "sidecar-container-container-container-container-container-container-container-container-",
      previous: true,
      tail: -1,
    },
    visible: ["container sidecar-", "previous run", "last 100 lines (default)"],
    overview: "previous run",
    id: "previous-pod-logs",
  },
  {
    group: "kubernetes_admin",
    name: "resources_list",
    args: {
      apiVersion: "v1",
      kind: "Pod",
      namespace: "apps",
      fieldSelector: "status.phase=Running,xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
      labelSelector: "app=demo-dddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
    },
    visible: ["Field: status.phase=Running", "Label: app=demo-"],
    overview: "List Pod \u00b7 v1 \u00b7 in namespace apps",
    id: "resource-list-selectors",
  },
  {
    group: "kubernetes_admin",
    name: "events_list",
    args: { namespace: "apps", fieldSelector: "type=Warning,reason-reason-reason-reason-reason-reason-reason-reason-" },
    visible: ["Show events matching", "type=Warning"],
    overview: "List events in namespace apps",
    id: "event-field-selector",
  },
  {
    group: "github",
    name: "update_pull_request_branch",
    args: {
      owner: "example",
      repo: "service",
      pullNumber: 42,
      expectedHeadSha: "0123456789abcdef0123456789abcdef01234567",
    },
    visible: ["Only if the PR head is", "0123456789abcdef0123456789abcdef01234567"],
    overview: "If unchanged",
    id: "conditional-pull-request-branch",
  },
  {
    group: "kubernetes_admin",
    name: "resources_delete",
    args: { apiVersion: "v1", kind: "Pod", name: "web-0", namespace: "apps", gracePeriodSeconds: 0 },
    visible: ["Use API version v1", "request a 0s grace period"],
    overview: "Request a 0s grace period",
    id: "resource-delete-grace-period",
  },
  {
    group: "tana",
    name: "get_or_create_calendar_node",
    args: { workspaceId: "workspace-123", granularity: "week", date: "2026-10-12" },
    visible: ["For week containing 2026-10-12", "2026-10-12", "workspace-123"],
    overview: "For week containing 2026-10-12",
    id: "calendar-context",
  },
];
for (const row of layouts) {
  const complete = completeCards.has(row.group + "." + row.name);
  for (const state of complete ? ["collapsed"] : ["collapsed", "expanded"]) {
    visual(`test_action_argument_layouts[${row.id}-${state}]`, "both", async (page, capture) => {
      const { section, title, key, disclosure, label, details } = await preview(page, row);
      if (state === "expanded") await disclosure.click();
      else {
        await expect(section.getByText(row.overview)).toBeVisible();
        if (row.name === "update_pull_request_branch")
          await expect(section).not.toContainText(String(row.args.expectedHeadSha));
        if (complete) await expect(disclosure).toHaveCount(0);
      }
      if (complete || state === "expanded")
        for (const value of row.visible) await expect(section.getByText(value)).toBeVisible();
      await decisions(section, title);
      if (key === "tana.get_or_create_calendar_node") {
        await expect(label).toContainText("Get or create Tana calendar node");
        await expect(details).toBeVisible();
      }
      await capture({ target: section });
    });
  }
}

const summaries: (Example & { id: string; visible: string })[] = [
  {
    group: "kubernetes_admin",
    name: "resources_get",
    args: { apiVersion: "apps/v1", kind: "Deployment", name: "web" },
    visible: "Read with API version apps/v1",
    id: "resource-get",
  },
  {
    group: "kubernetes_admin",
    name: "pods_list_in_namespace",
    args: { namespace: "apps", labelSelector: "app=web", fieldSelector: "status.phase=Running" },
    visible: "status.phase=Running",
    id: "pods-in-namespace",
  },
  {
    group: "kubernetes_admin",
    name: "resources_list",
    args: { apiVersion: "v1", kind: "Pod", namespace: "apps", labelSelector: "app=web" },
    visible: "app=web",
    id: "resource-list",
  },
  {
    group: "kubernetes_admin",
    name: "pods_get",
    args: { name: "web-0", namespace: "apps" },
    visible: "Get Pod apps/web-0",
    id: "pod-get",
  },
  {
    group: "kubernetes_admin",
    name: "pods_log",
    args: { name: "web-0", previous: true, tail: -1 },
    visible: "Read last 100 lines (default)",
    id: "pod-log",
  },
  {
    group: "kubernetes_admin",
    name: "resources_delete",
    args: { apiVersion: "v1", kind: "Pod", name: "web-0", namespace: "apps", gracePeriodSeconds: 0 },
    visible: "request a 0s grace period",
    id: "resource-delete",
  },
  {
    group: "kubernetes_admin",
    name: "events_list",
    args: { namespace: "apps", fieldSelector: "type=Warning" },
    visible: "type=Warning",
    id: "events-list",
  },
  {
    group: "github",
    name: "create_pull_request",
    args: {
      owner: "example",
      repo: "repo",
      title: "Update docs",
      head: "docs",
      base: "devel",
      draft: true,
      maintainer_can_modify: false,
      reviewers: ["reviewer1", "reviewer2"],
    },
    visible: "Update docs",
    id: "github-pr",
  },
  {
    group: "kubernetes_admin",
    name: "pods_exec",
    args: { name: "web-0", namespace: "apps", container: "main", command: ["printenv", "POD_NAME"] },
    visible: "printenv POD_NAME",
    id: "pod-exec",
  },
  {
    group: "gmail",
    name: "drafts_create",
    args: {
      to: ["reviewer@example.com", "owner@example.com"],
      cc: ["team@example.com"],
      subject: "Deployment review",
      body: "Please review.\nConfirm the rollout.\nCheck the deployment notes.\nReply with any blockers.",
      thread_id: "existing-thread-123",
    },
    visible: "reviewer@example.com",
    id: "gmail-draft",
  },
  {
    group: "gmail",
    name: "drafts_create",
    args: {
      to: ["reviewer@example.com"],
      cc: ["team@example.com"],
      subject: "Deployment review",
      body: "Please review.\nConfirm the rollout.\nCheck the deployment notes.\nReply with any blockers.",
    },
    visible: "reviewer@example.com",
    id: "gmail-draft-new",
  },
  {
    group: "gmail",
    name: "threads_list",
    args: { q: "from:deployments@example.com", maxResults: 5 },
    visible: "from:deployments@example.com",
    id: "gmail-search",
  },
  {
    group: "sandbox",
    name: "exec",
    args: {
      name: "script-environment",
      script: 'for f in *.txt; do\n  printf "%s\\n" "$f"\ndone',
      timeout_seconds: 60,
      max_output_bytes: 4096,
      cwd: "/workspace",
    },
    visible: "Working directory /workspace",
    id: "sandbox-exec",
  },
  {
    group: "sandbox",
    name: "create",
    args: { name: "new-environment", template: "python" },
    visible: "python",
    id: "sandbox-create",
  },
  {
    group: "sandbox",
    name: "get",
    args: { name: "inspected-environment" },
    visible: "Inspect sandbox inspected-environment",
    id: "sandbox-get",
  },
  {
    group: "sandbox",
    name: "dispose",
    args: { name: "disposed-environment" },
    visible: "Dispose sandbox disposed-environment",
    id: "sandbox-dispose",
  },
  { group: "sandbox", name: "list", args: {}, visible: "List sandboxes", id: "sandbox-list" },
  {
    group: "grocy_sf",
    name: "products_list",
    args: { detail: "full" },
    visible: "List Grocy products",
    id: "grocy-products",
  },
  { group: "grocy_sf", name: "quantity_units_list", args: {}, visible: "List quantity units", id: "grocy-units" },
];
for (const row of summaries) {
  visual(`test_compact_action_summaries[${row.id}]`, "both", async (page, capture) => {
    const { section, title, key, reply, disclosure, collapsed, opened, label, details } = await preview(page, row);
    if (key === "gmail.drafts_create") {
      await expect(label).toContainText("Create unsent draft");
      await expect(collapsed.getByText("Deployment review", { exact: true })).toBeVisible();
      if (reply)
        await expect(collapsed.getByRole("link", { name: "Rollout planning", exact: true })).toHaveAttribute(
          "href",
          "https://mail.google.com/mail/u/0/#all/existing-thread-123"
        );
      await expect(collapsed.getByText("Cc team@example.com", { exact: true })).toBeVisible();
      await decisions(section, title);
      await capture({ checkpoint: "collapsed", target: section });
    }
    if (key === "github.create_pull_request") {
      for (const chip of ["draft", "maintainers cannot edit", "review from reviewer1, reviewer2"])
        await expect(collapsed.getByText(chip, { exact: true })).toBeVisible();
      await capture({ checkpoint: "collapsed", target: section });
    }
    if (completeCards.has(key)) await expect(disclosure).toHaveCount(0);
    else {
      const bounds = await disclosure.boundingBox();
      if (!bounds) throw new Error("Missing disclosure bounds");
      await disclosure.click({ position: { x: bounds.width - 4, y: bounds.height - 3 } });
    }
    await expect(section.getByText(row.visible)).toBeVisible();
    if (key === "gmail.drafts_create") {
      await expect(opened.getByText("Reply with any blockers.")).toBeVisible();
      await decisions(opened, title);
    }
    if (key === "kubernetes_admin.pods_list_in_namespace") await expect(label).toContainText("List pods in namespace");
    if (key === "gmail.threads_list") {
      await expect(label).toContainText("Gmail: Search threads");
      await expect(collapsed.getByText("Up to 5 threads", { exact: true })).toHaveCount(0);
      await expect(opened.getByText("Up to 5 threads")).toBeVisible();
    }
    if (row.group === "grocy_sf") {
      const labels: Record<string, string> = {
        products_list: "List Grocy products",
        quantity_units_list: "List quantity units",
        get_system_info: "Show Grocy system information",
      };
      await expect(label).toContainText(labels[row.name]!);
    }
    await expect(details).toBeVisible();
    if (
      (row.group === "sandbox" && ["get", "dispose", "list", "create"].includes(row.name)) ||
      (row.group === "kubernetes_admin" &&
        ["resources_get", "pods_list_in_namespace", "pods_get", "pods_log", "resources_delete"].includes(row.name))
    )
      await decisions(section, title);
    await capture({ target: section });
  });
}

const commands: (Example & { id: string; token: string })[] = [
  {
    group: "ssh",
    name: "exec",
    args: {
      host: "archive.example.com",
      user: "backup",
      command:
        "for target in mirror-a mirror-b mirror-c; do rsync --archive --delete --compress --exclude='*.tmp' --exclude='.cache' /srv/backups/ backup@$target.example.com:/srv/mirror/ && echo \"synced $target\" || echo \"failed $target\" >&2; done; tar --create --zstd --file /srv/archive/backups-$(date +%F).tar.zst /srv/backups",
    },
    token: "keyword",
    id: "ssh-exec",
  },
  {
    group: "kubernetes_admin",
    name: "pods_exec",
    args: {
      name: "web-0",
      namespace: "apps",
      command: [
        "sh",
        "-c",
        'for log in /var/log/app/*.log; do gzip --keep --force "$log" && echo "compressed $log"; done; find /var/log/app -name \'*.gz\' -mtime +14 -print -delete; df --human-readable /var/log/app',
      ],
    },
    token: "string",
    id: "pod-exec",
  },
];
for (const row of commands)
  for (const state of ["collapsed", "expanded"]) {
    visual(`test_compact_exec_long_command[${row.id}-${state}]`, "both", async (page, capture) => {
      const { section, disclosure, opened, collapsed } = await preview(page, row);
      if (state === "expanded") {
        await disclosure.click();
        await expect(opened).toBeVisible();
        await expect(section.locator(".ui-code-block-placeholder")).toHaveCount(0);
      } else {
        await expect(collapsed.locator(".ui-tok-" + row.token).first()).toBeVisible();
        const measured = await collapsed.evaluate((row) => {
          const text = row.firstElementChild!;
          return {
            height: text.getBoundingClientRect().height,
            lineHeight: parseFloat(getComputedStyle(text).lineHeight),
            clipped: text.scrollHeight > text.clientHeight,
          };
        });
        expect(measured.clipped).toBe(true);
        expect(measured.height).toBeLessThan(4 * measured.lineHeight);
      }
      await waitForStable(page);
      await capture({ target: section });
    });
  }

for (const [id, group, name] of [
  ["unregistered-action", "ssh", "list_targets"],
  ["unknown-action", "uncatalogued", "unknown_action"],
  ["schema-mismatch", "kubernetes_admin", "resources_get"],
] as const) {
  visual(`test_action_argument_fallbacks_use_json_view[${id}]`, desktop, async (page, capture) => {
    const { section, title, opened, disclosure } = await preview(page, {
      group,
      name,
      args: { vendor_field: "fixture" },
    });
    await disclosure.click();
    await expect(opened).toContainText('"vendor_field": "fixture"');
    await expect(opened.getByText("Details shown as recorded data", { exact: true })).toBeVisible();
    await expect(section.getByRole("button", { name: "Approve " + title })).toHaveCount(0);
    await capture({ target: section });
  });
}

visual("test_compact_pr_with_description_offers_card_decisions", "both", async (page, capture) => {
  const first = "Important PR description visible on the compact card.";
  const { section, title, collapsed, disclosure, details } = await preview(page, {
    group: "github",
    name: "create_pull_request",
    args: {
      owner: "example",
      repo: "repo",
      title: "Update docs",
      head: "docs",
      base: "devel",
      body:
        first +
        "\nSecond paragraph explains the rollout and its verification.\nFinal paragraph lists the remaining review questions.",
    },
  });
  await expect(collapsed.getByText(first)).toBeVisible();
  await decisions(section, title);
  await capture({ checkpoint: "collapsed", target: section });
  await disclosure.click();
  await expect(section.getByText(first)).toBeVisible();
  await decisions(section, title);
  await expect(details).toBeVisible();
  await capture({ target: section });
});
visual("test_compact_pull_request_search_offers_card_decisions", "both", async (page, capture) => {
  const { section, title, collapsed, disclosure, opened } = await preview(page, {
    group: "github",
    name: "search_pull_requests",
    args: {
      owner: "example",
      repo: "repo",
      query: "is:open label:bug",
      page: 2,
      perPage: 10,
      sort: "updated",
      order: "desc",
      fields: ["number", "title", "state", "html_url"],
    },
  });
  for (const value of ["is:open label:bug", "example", "repo"]) await expect(collapsed).toContainText(value);
  for (const value of ["Page 2", "results per page", "Sort by", "Order:", "Fields:"])
    await expect(collapsed).not.toContainText(value);
  await decisions(section, title);
  await capture({ checkpoint: "collapsed", target: section });
  await disclosure.click();
  for (const value of ["Page 2", "Page size 10"]) await expect(opened.getByText(value, { exact: true })).toBeVisible();
  await capture({ checkpoint: "expanded", target: section });
});
