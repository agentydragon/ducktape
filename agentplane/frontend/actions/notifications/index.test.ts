import { describe, expect, it } from "vitest";

import type { JsonValue } from "@bufbuild/protobuf";

import { actionRequest } from "../testing/proto_fixtures";
import { formatActionNotification, notificationTarget } from "./index";
import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { SessionDispatcherService } from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { HistoryService } from "../../../history_service/api/history_service_pb";
import { rpcInvocation } from "../testing/rpc_fixtures";

const environments = EnvironmentService.method;
const sessions = SessionDispatcherService.method;
const history = HistoryService.method;
const TEST_SESSION = "test-session";
const TEST_COMMAND = "test-command";

// [Action name, arguments, notification's Action title, notification text when it is not the description]
const kubernetesNotificationCases: [string, { [key: string]: JsonValue }, string, string?][] = [
  ["resources_create_or_update", { resource: "apiVersion: v1\nkind: Secret" }, "Apply Secret"],
  [
    "resources_create_or_update",
    {
      resource:
        "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: b\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n",
    },
    "Apply 3 Kubernetes resources: ConfigMap a, ConfigMap b, and 1 more",
  ],
  [
    "resources_get",
    { apiVersion: "apps/v1", kind: "Deployment", name: "api", namespace: "apps" },
    "Get Deployment apps/api",
  ],
  [
    "resources_delete",
    { apiVersion: "apps/v1", kind: "Deployment", name: "api", namespace: "apps", gracePeriodSeconds: 0 },
    "⚠ Delete Deployment apps/api",
  ],
  [
    "resources_delete",
    { apiVersion: "v1", kind: "PersistentVolume", name: "test-volume" },
    "⚠ Delete PersistentVolume test-volume",
  ],
  [
    "resources_list",
    { apiVersion: "v1", kind: "Node" },
    "List Node · v1 · cluster-wide",
    "No selectors · No page limit",
  ],
  [
    "resources_list",
    { apiVersion: "v1", kind: "PersistentVolumeClaim", namespace: "apps", labelSelector: "app=api" },
    "List PersistentVolumeClaim · v1 · in namespace apps",
    "Label: app=api · No page limit",
  ],
  ["events_list", { namespace: "apps", fieldSelector: "type=Warning" }, "List events in namespace apps"],
  ["pods_delete", { name: "api-0", namespace: "apps" }, "⚠ Delete Pod apps/api-0"],
  [
    "pods_list_in_namespace",
    { namespace: "apps", labelSelector: "app=api", fieldSelector: "status.phase=Running" },
    "List pods in namespace apps",
  ],
  [
    "pods_exec",
    { name: "api-0", namespace: "apps", container: "api", command: ["printf", "%s\n", "hello world"] },
    "Run command in Pod apps/api-0",
    "$ printf '%s\n' 'hello world' · Container api",
  ],
  ["pods_get", { name: "api-0", namespace: "apps" }, "Get Pod apps/api-0"],
  [
    "pods_log",
    { name: "api-0", namespace: "apps", container: "api", previous: false, tail: 50 },
    "View logs for Pod apps/api-0, container api, last 50 lines",
  ],
];

const fixedKubernetesNotificationCases: [string, { [key: string]: JsonValue }, string][] = [
  ["pods_list", {}, "List Pods across namespaces"],
  ["namespaces_list", {}, "List Kubernetes namespaces"],
  ["projects_list", {}, "List OpenShift projects"],
  ["nodes_log", { name: "worker-1", query: "kubelet" }, "View Kubernetes Node logs"],
  ["nodes_stats_summary", { name: "worker-1" }, "Read Kubernetes Node statistics"],
  ["nodes_top", {}, "Read Kubernetes Node metrics"],
  ["pods_top", {}, "Read Kubernetes Pod metrics"],
  ["pods_run", { image: "private-registry.example.test/app" }, "Run Kubernetes Pod"],
  ["resources_scale", { apiVersion: "apps/v1", kind: "Deployment", name: "web" }, "Review Kubernetes resource scale"],
  [
    "resources_scale",
    { apiVersion: "apps/v1", kind: "Deployment", name: "web", scale: 0 },
    "Set Kubernetes replica count",
  ],
  ["configuration_view", {}, "Read Kubernetes configuration"],
];

const malformedKubernetesNotificationCases: [string, { [key: string]: JsonValue }][] = [
  ["resources_create_or_update", { resource: 123 }],
  ["resources_get", { apiVersion: "apps/v1", kind: "Deployment", name: "api", namespace: 7 }],
  ["resources_delete", { apiVersion: "apps/v1", kind: "Deployment", name: "api", gracePeriodSeconds: "0" }],
  ["pods_delete", { name: "api-0", namespace: 7 }],
  ["pods_list_in_namespace", { namespace: "apps", labelSelector: 123 }],
  ["pods_exec", { name: "api-0", namespace: "apps", command: "id" }],
  ["pods_get", { name: "api-0", namespace: 7 }],
  ["pods_log", { name: "api-0", namespace: "apps", previous: "false" }],
  ["resources_list", { apiVersion: "v1", kind: 7 }],
  ["events_list", { namespace: 7 }],
];

describe("action notification formatting", () => {
  it.each([
    ["google_calendar", "create_event", "Create Google Calendar event"],
    ["google_calendar", "list_event_instances", "List Google Calendar event occurrences"],
    ["home_assistant", "ha_manage_backup", "Manage Home Assistant backup"],
    ["sandbox", "get_template", "Inspect Sandbox template"],
    ["ssh", "list_targets", "List SSH targets"],
  ])("uses specific copy for %s / %s without including arbitrary arguments", (group, name, title) => {
    expect(
      formatActionNotification(
        actionRequest({
          action: { group, name },
          presentationContract: group === "google_calendar" ? `${group}.${name}` : "",
          arguments: { name: "private-resource-name" },
          title: "",
          description: "Check the reviewed request.",
        })
      )
    ).toEqual({ title, text: "Check the reviewed request." });
  });

  it("keeps automation targets and configuration out of the push notification", () => {
    expect(
      formatActionNotification(
        actionRequest({
          action: { group: "home_assistant", name: "ha_config_set_automation" },
          arguments: { identifier: "automation.study", config: { alias: "Private schedule" } },
          title: "",
          description: "Check the schedule.",
        })
      )
    ).toEqual({ title: "Review automation configuration change", text: "Check the schedule." });
  });

  it.each([
    { ...rpcInvocation(environments.listEnvironments, { limit: 10 }), title: "List environments" },
    {
      ...rpcInvocation(environments.getEnvironment, { environmentUid: "target-1" }),
      title: "Inspect environment target-1",
    },
    {
      ...rpcInvocation(environments.resumeEnvironment, {
        environmentUid: "target-1",
        resumeToken: "test-resume-token",
      }),
      title: "Resume environment target-1",
    },
    { ...rpcInvocation(environments.listVolumes, { afterUid: "volume-1" }), title: "List volumes" },
    {
      ...rpcInvocation(environments.deleteEnvironment, { environmentUid: "target-1" }),
      title: "Delete environment target-1",
    },
    { ...rpcInvocation(environments.getVolume, { uid: "volume-1" }), title: "Inspect volume volume-1" },
    { ...rpcInvocation(environments.deleteVolume, { uid: "volume-1" }), title: "Delete volume volume-1" },
    { ...rpcInvocation(sessions.createSession, { sessionId: TEST_SESSION }), title: "Create Session" },
    { ...rpcInvocation(sessions.getSession, { sessionId: TEST_SESSION }), title: "Read Dispatcher Session" },
    { ...rpcInvocation(sessions.listSessions, { limit: 20 }), title: "List Sessions" },
    { ...rpcInvocation(sessions.getDispatch, { commandId: TEST_COMMAND }), title: "Read command delivery" },
    {
      ...rpcInvocation(sessions.submitInput, {
        sessionId: TEST_SESSION,
        commandId: TEST_COMMAND,
        text: "Private draft text",
      }),
      title: "Submit Session input",
    },
    { ...rpcInvocation(sessions.cancelDispatch, { commandId: TEST_COMMAND }), title: "Cancel Session command" },
    {
      ...rpcInvocation(sessions.interruptTurn, { sessionId: TEST_SESSION, commandId: TEST_COMMAND, turnId: "turn-1" }),
      title: "Interrupt Session turn",
    },
    {
      ...rpcInvocation(sessions.changeModel, { sessionId: TEST_SESSION, commandId: TEST_COMMAND, model: "test-model" }),
      title: "Change Session model",
    },
    {
      ...rpcInvocation(sessions.changeReasoningEffort, {
        sessionId: TEST_SESSION,
        commandId: TEST_COMMAND,
        effort: "high",
      }),
      title: "Change Session reasoning effort",
    },
    { ...rpcInvocation(history.getSessionSummary, { sessionId: TEST_SESSION }), title: "Read Session summary" },
    {
      ...rpcInvocation(history.readSessionEvents, {
        sessionId: TEST_SESSION,
        select: { case: "afterCursor", value: 12n },
      }),
      title: "Read Session events",
    },
    { ...rpcInvocation(history.listSessionTurns, { sessionId: TEST_SESSION, limit: 20 }), title: "List Session turns" },
    // A handwritten Action with no proto messages.
    {
      group: "history",
      name: "wait_for_turn",
      args: { session_id: TEST_SESSION, after_cursor: "12", wait_seconds: 15 },
      title: "Wait for a Session turn",
    },
  ])("formats $group / $name", ({ group, name, args, title }) => {
    expect(
      formatActionNotification(
        actionRequest({ action: { group, name }, arguments: args, title: "", description: "Requested from a Session." })
      )
    ).toEqual({ title, text: "Requested from a Session." });
  });

  it.each([
    {
      ...rpcInvocation(environments.deleteEnvironment, { environmentUid: "uid-1" }),
      resolved: "box",
      title: "Delete environment · box",
    },
    {
      ...rpcInvocation(environments.getVolume, { uid: "uid-1" }),
      resolved: "workspace of box",
      title: "Inspect volume · workspace of box",
    },
    {
      ...rpcInvocation(sessions.submitInput, { sessionId: "uid-1", commandId: TEST_COMMAND }),
      resolved: "Fix export",
      title: "Submit Session input · Fix export",
    },
    {
      group: "history",
      name: "wait_for_turn",
      args: { session_id: "uid-1" },
      resolved: "Fix export",
      title: "Wait for a Session turn · Fix export",
    },
  ])("names the target of $group / $name by its resolved name", ({ group, name, args, resolved, title }) => {
    const request = actionRequest({ action: { group, name }, arguments: args, title: "" });
    expect(notificationTarget(request)?.id).toBe("uid-1");
    expect(formatActionNotification(request, new Map([["uid-1", resolved]])).title).toBe(title);
  });

  it.each([
    rpcInvocation(sessions.createSession, { sessionId: TEST_SESSION }),
    rpcInvocation(environments.createVolume, { uid: "volume-1" }),
  ])("looks up no name for the record $group / $name creates", ({ group, name, args }) => {
    expect(notificationTarget(actionRequest({ action: { group, name }, arguments: args, title: "" }))).toBeUndefined();
  });

  it("snapshots the fallback for an unhandled Action", () => {
    const request = actionRequest({
      action: { group: "finance", name: "transfer" },
      arguments: { recipient: "vendor", amount: 400, account: "checking" },
      title: "Transfer $400 to vendor",
      description: "Invoice 2026-04-18.",
    });

    expect(formatActionNotification(request)).toMatchInlineSnapshot(`
      {
        "text": "Invoice 2026-04-18.",
        "title": "Transfer $400 to vendor · finance / transfer",
      }
    `);
  });

  it("snapshots SSH exec with its target, command, and timeout", () => {
    const request = actionRequest({
      action: { group: "ssh", name: "exec" },
      arguments: { user: "deploy", host: "build-01", command: "df -h", timeout_seconds: 30 },
      title: "Check disk space",
      description: "Run the disk usage check on the build host.",
    });

    expect(formatActionNotification(request)).toMatchInlineSnapshot(`
      {
        "text": "$ df -h · Timeout 30 s",
        "title": "Check disk space · Run command on deploy@build-01",
      }
    `);
  });

  it.each([
    ["shell.ssh_exec", { group: "ssh", name: "exec" }, { user: "deploy", host: "build-01", command: "df -h" }],
    [
      "shell.pods_exec",
      { group: "kubernetes_admin", name: "pods_exec" },
      { name: "api-0", namespace: "apps", command: ["df", "-h"] },
    ],
  ])("shows the command of a %s request", (contract, action, args) => {
    const request = actionRequest({
      action,
      presentationContract: contract,
      arguments: args,
      title: "Check disk space",
      description: null,
    });

    expect(formatActionNotification(request).text).toBe("$ df -h");
  });

  it("marks an SSH command that runs as root", () => {
    const request = actionRequest({
      action: { group: "ssh", name: "exec" },
      arguments: { user: "root", host: "build-01", command: "df -h" },
      title: "Check disk space",
      description: null,
    });

    expect(formatActionNotification(request).title).toBe("Check disk space · ⚠ Run command on root@build-01");
  });

  it("snapshots sandbox exec with its target, script, and settings", () => {
    const request = actionRequest({
      action: { group: "sandbox", name: "exec" },
      arguments: {
        name: "test-sandbox",
        script: "git status",
        timeout_seconds: 60,
        max_output_bytes: 4096,
        cwd: "/workspace",
      },
      title: "Check the checkout",
      description: null,
    });

    expect(formatActionNotification(request)).toMatchInlineSnapshot(`
      {
        "text": "$ git status · Working directory /workspace · Timeout 60 s · Output limit 4096 bytes per stream",
        "title": "Check the checkout · Run command in sandbox test-sandbox",
      }
    `);
  });

  it("uses the human-facing Action label instead of the technical identity", () => {
    const request = actionRequest({
      action: { group: "kubernetes_admin", name: "pods_list_in_namespace" },
      arguments: { namespace: "tofu-controller" },
      title: "Check the controller pods",
      description: "Confirm the controller is ready.",
    });

    expect(formatActionNotification(request)).toEqual({
      title: "Check the controller pods · List pods in namespace tofu-controller",
      text: "Confirm the controller is ready.",
    });
  });

  it("does not duplicate an Action title that already matches the caller title", () => {
    const request = actionRequest({
      action: { group: "kubernetes_admin", name: "pods_list_in_namespace" },
      arguments: { namespace: "tofu-controller" },
      title: "List pods in namespace tofu-controller",
      description: "Confirm the controller is ready.",
    });

    expect(formatActionNotification(request).title).toBe("List pods in namespace tofu-controller");
  });

  it("uses Tana's human-facing Action description in the notification title", () => {
    const request = actionRequest({
      action: { group: "tana", name: "get_or_create_calendar_node" },
      presentationContract: "tana.get_or_create_calendar_node",
      arguments: { workspaceId: "workspace-1", granularity: "week" },
      title: "Prepare this week's planning page",
      description: "Create the planning page if it does not exist.",
    });

    expect(formatActionNotification(request)).toEqual({
      title: "Prepare this week's planning page · Get or create calendar node",
      text: "Create the planning page if it does not exist.",
    });
  });

  it("uses Tana operation titles without adding resolved node or argument data to push", () => {
    const request = actionRequest({
      action: { group: "tana", name: "set_field_content" },
      presentationContract: "tana.set_field_content",
      arguments: { nodeId: "private-id", attributeId: "private-field", content: "private value" },
      title: "Update the planning page",
      description: "Review the requested update.",
    });

    expect(formatActionNotification(request, new Map([["private-id", "Private title"]]))).toEqual({
      title: "Update the planning page · Change Tana field content",
      text: "Review the requested update.",
    });
  });

  it("uses human-facing descriptions for Grocy's no-lookup Actions", () => {
    const cases = [
      ["products_list", "List Grocy products"],
      ["quantity_units_list", "List quantity units"],
      ["get_system_info", "Show Grocy system information"],
    ] as const;

    for (const [name, actionTitle] of cases) {
      const request = actionRequest({
        action: { group: "renamed-mount", name },
        presentationContract: `grocy.${name}`,
        arguments: {},
        title: "Check the pantry service",
        description: "Read-only Grocy request.",
      });

      expect(formatActionNotification(request)).toEqual({
        title: `Check the pantry service · ${actionTitle}`,
        text: "Read-only Grocy request.",
      });
    }
  });

  it("adds Gmail's draft description through the shared notification title combiner", () => {
    const request = actionRequest({
      action: { group: "mail-alias", name: "drafts_create" },
      presentationContract: "gmail.drafts_create",
      arguments: { to: ["reader@example.com"], subject: "Release notes", body: "Ready to review." },
      title: "Prepare the release email",
      description: "Check the recipients and body before approving.",
    });

    expect(formatActionNotification(request)).toEqual({
      title: "Prepare the release email · Gmail: Draft email",
      text: "Check the recipients and body before approving.",
    });
  });

  it("uses Gmail's thread-search description without duplicating a matching caller title", () => {
    const request = actionRequest({
      action: { group: "mail-alias", name: "threads_list" },
      presentationContract: "gmail.threads_list",
      arguments: { q: "from:alerts@example.com" },
      title: "Gmail: Search threads",
      description: null,
    });

    expect(formatActionNotification(request)).toEqual({
      title: "Gmail: Search threads",
      text: "Action requires approval",
    });
  });

  it.each([
    ["drafts_delete", "Delete Gmail draft"],
    ["drafts_get", "Read Gmail draft"],
    ["drafts_list", "Search Gmail drafts"],
    ["drafts_update", "Replace Gmail draft"],
    ["filters_create", "Create Gmail filter"],
    ["filters_delete", "Delete Gmail filter"],
    ["filters_get", "Read Gmail filter"],
    ["filters_list", "List Gmail filters"],
    ["labels_create", "Create Gmail label"],
    ["labels_delete", "Delete Gmail label"],
    ["labels_get", "Read Gmail label"],
    ["labels_list", "List Gmail labels"],
    ["labels_patch", "Update Gmail label"],
    ["messages_get", "Read Gmail message"],
    ["threads_get", "Read Gmail thread"],
  ])("formats the Gmail notification for %s using caller-approved copy", (name, title) => {
    const request = actionRequest({
      action: { group: "renamed-mount", name },
      presentationContract: `gmail.${name}`,
      arguments: { to: ["test-address@example.com"], subject: "Private example subject" },
      title: "Review Gmail access",
      description: null,
    });
    expect(formatActionNotification(request, new Map([["target", "Private example name"]]))).toEqual({
      title: `Review Gmail access · ${title}`,
      text: "Action requires approval",
    });
  });

  it.each(kubernetesNotificationCases)(
    "formats the Kubernetes notification for %s",
    (name, args, actionTitle, text = "The controller is waiting for this change.") => {
      const request = actionRequest({
        action: { group: "kubernetes_admin", name },
        arguments: args,
        title: "Review the cluster operation",
        description: "The controller is waiting for this change.",
      });

      expect(formatActionNotification(request)).toEqual({
        title: `Review the cluster operation · ${actionTitle}`,
        text,
      });
    }
  );

  it.each(fixedKubernetesNotificationCases)("formats the Kubernetes operation title for %s", (name, args, title) => {
    const request = actionRequest({
      action: { group: "kubernetes_admin", name },
      arguments: args,
      title: "Review the cluster operation",
    });
    expect(formatActionNotification(request)).toEqual({
      title: `Review the cluster operation · ${title}`,
      text: "Action requires approval",
    });
  });

  it.each(kubernetesNotificationCases)("falls back for %s when arguments contain an unknown field", (name, args) => {
    const request = actionRequest({
      action: { group: "kubernetes_admin", name },
      arguments: { ...args, unshown: true },
      title: "Review the cluster operation",
      description: "The controller is waiting for this change.",
    });

    expect(formatActionNotification(request).title).toBe(`Review the cluster operation · kubernetes_admin / ${name}`);
  });

  it.each(malformedKubernetesNotificationCases)("falls back for malformed %s arguments", (name, args) => {
    const request = actionRequest({
      action: { group: "kubernetes_admin", name },
      arguments: args,
      title: "Review the cluster operation",
      description: "The controller is waiting for this change.",
    });

    expect(formatActionNotification(request).title).toBe(`Review the cluster operation · kubernetes_admin / ${name}`);
  });

  it.each([
    ["resources_get", { name: "api" }],
    ["resources_delete", { kind: "Deployment" }],
    ["pods_delete", { namespace: "apps" }],
    ["pods_list_in_namespace", { namespace: "" }],
    ["pods_exec", { namespace: "apps" }],
    ["pods_get", { namespace: "apps" }],
    ["pods_log", { namespace: "apps" }],
  ] as const)("uses the generic identity for %s when its displayed target is missing", (name, args) => {
    const request = actionRequest({
      action: { group: "kubernetes_admin", name },
      arguments: args,
      title: "Review the cluster operation",
      description: "The controller is waiting for this change.",
    });

    expect(formatActionNotification(request)).toEqual({
      title: `Review the cluster operation · kubernetes_admin / ${name}`,
      text: "The controller is waiting for this change.",
    });
  });

  it("names a GitHub push's target and lists its commit message and first files by UTF-8 size", () => {
    const request = actionRequest({
      action: { group: "github", name: "push_files" },
      presentationContract: "github.push_files",
      arguments: {
        owner: "test-owner",
        repo: "test-repo",
        branch: "test-branch",
        message: "test: update fixtures",
        files: [
          { path: "test/accented.txt", content: "é".repeat(406) },
          { path: "test/small.txt", content: "x".repeat(1906) },
          { path: "test/large.txt", content: "x".repeat(72047) },
          { path: "test/extra-1.txt", content: "" },
          { path: "test/extra-2.txt", content: "" },
        ],
      },
      title: "Push the test fixtures",
      description: "Description the notification does not need.",
    });

    expect(formatActionNotification(request)).toEqual({
      title: "Push the test fixtures · Push 5 files to test-branch in test-owner/test-repo",
      text: [
        "test: update fixtures",
        "test/accented.txt · 812 B",
        "test/small.txt · 1.9 KB",
        "test/large.txt · 72 KB",
        "and 2 more files",
      ].join("\n"),
    });
  });

  it("names what a GitHub pull request update changes and shows the new text", () => {
    const request = actionRequest({
      action: { group: "github", name: "update_pull_request" },
      presentationContract: "github.update_pull_request",
      arguments: {
        owner: "test-owner",
        repo: "test-repo",
        pullNumber: 7,
        state: "closed",
        title: "Test title",
        body: "Closed pending test evidence.",
      },
      title: "Close the test PR",
      description: null,
    });

    expect(formatActionNotification(request)).toEqual({
      title: "Close the test PR · Close test-owner/test-repo#7: retitle, replace description",
      text: "New title: Test title\nClosed pending test evidence.",
    });
  });

  it("uses the caller's description when a pull request update carries no new text", () => {
    const request = actionRequest({
      action: { group: "github", name: "update_pull_request" },
      presentationContract: "github.update_pull_request",
      arguments: { owner: "test-owner", repo: "test-repo", pullNumber: 7, draft: false },
      title: "Ready the test PR",
      description: "CI is green.",
    });

    expect(formatActionNotification(request)).toEqual({
      title: "Ready the test PR · Update test-owner/test-repo#7: mark ready for review",
      text: "CI is green.",
    });
  });

  it("names a GitHub branch with its source and repository", () => {
    const request = actionRequest({
      action: { group: "github", name: "create_branch" },
      presentationContract: "github.create_branch",
      arguments: { owner: "test-owner", repo: "test-repo", branch: "test-branch", from_branch: "test-base" },
      title: "Create the test branch",
      description: "Branch for the test change.",
    });

    expect(formatActionNotification(request)).toEqual({
      title: "Create the test branch · Create branch test-branch from test-base in test-owner/test-repo",
      text: "Branch for the test change.",
    });
  });

  it("names a GitHub pull request's base and title, then its head, settings and description", () => {
    const request = actionRequest({
      action: { group: "github", name: "create_pull_request" },
      presentationContract: "github.create_pull_request",
      arguments: {
        owner: "test-owner",
        repo: "test-repo",
        title: "Test title",
        head: "test-head",
        base: "test-base",
        body: "Test description.",
        draft: true,
        maintainer_can_modify: false,
      },
      title: "Open the test PR",
      description: null,
    });

    expect(formatActionNotification(request)).toEqual({
      title: "Open the test PR · Open PR into test-base of test-owner/test-repo: Test title",
      text: "from test-head · draft · maintainers cannot edit\nTest description.",
    });
  });

  it.each(["push_files", "update_pull_request", "create_branch", "create_pull_request"])(
    "falls back for GitHub %s arguments with a field the formatter cannot show",
    (name) => {
      const request = actionRequest({
        action: { group: "github", name },
        presentationContract: `github.${name}`,
        arguments: { owner: "test-owner", repo: "test-repo", unshown: true },
        title: "Review the GitHub change",
        description: "Caller description.",
      });

      expect(formatActionNotification(request)).toEqual({
        title: `Review the GitHub change · github / ${name}`,
        text: "Caller description.",
      });
    }
  );

  it("falls back when SSH arguments contain fields the widget cannot show", () => {
    const request = actionRequest({
      action: { group: "ssh", name: "exec" },
      arguments: { user: "deploy", host: "build-01", command: "df -h", unrecognized: "value" },
      title: "Check disk space",
      description: "Run the disk usage check on the build host.",
    });

    expect(formatActionNotification(request)).toMatchInlineSnapshot(`
      {
        "text": "Run the disk usage check on the build host.",
        "title": "Check disk space · ssh / exec",
      }
    `);
  });
});
