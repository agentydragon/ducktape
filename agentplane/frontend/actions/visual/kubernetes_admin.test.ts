import { expect } from "playwright/test";
import { presentations } from "./presentation_cases";

presentations("kubernetes_admin", [
  {
    name: "pods_list_in_namespace",
    arguments: { namespace: "apps", labelSelector: "app=web", fieldSelector: "status.phase=Running" },
    result:
      "NAMESPACE   APIVERSION   KIND   NAME    READY   STATUS             RESTARTS   AGE   LABELS\napps        v1           Pod    web-0   1/2     CrashLoopBackOff   2          4m    app=web\n",
    resultText: "1/2 ready",
  },
  {
    name: "resources_create_or_update",
    arguments: {
      resource:
        '{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "settings", "namespace": "apps"}, "data": {"mode": "safe"}}',
    },
    result:
      "# The following resources (YAML) have been created or updated successfully\n- apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: settings, namespace: apps}\n  data: {mode: safe}\n",
    resultText: "Resources applied",
  },
  {
    name: "pods_delete",
    arguments: { name: "web-0", namespace: "apps" },
    result: "Pod deleted successfully",
    resultText: "Deletion accepted",
    compactCardExpands: false,
  },
  {
    name: "pods_exec",
    arguments: {
      name: "web-0",
      namespace: "apps",
      container: "main",
      command: ["bash", "-euc", 'cd /var/log; printf "%s\\n" "$1"', "bash", "hello\nworld"],
    },
    result: "hello\nworld",
    resultText: "hello",
    livePreview: [
      "shell-command-preview",
      {
        program: "bash -euc",
        positionalArguments: ["bash", "hello\nworld"],
        shellText: 'cd /var/log\nprintf "%s\\n" "$1"\n',
        changed: true,
      },
      'printf "%s\\n" "$1"',
    ],
    checkCompact: async (sidebar) => {
      await expect(sidebar).toContainText("2 positional arguments");
    },
    checkExpanded: async (sidebar) => {
      await sidebar.getByRole("button", { name: "2 positional arguments" }).click();
      await expect(sidebar.locator(".cm-line").filter({ hasText: '"$1": "hello\\nworld"' })).toBeVisible();
    },
  },
  {
    name: "resources_get",
    arguments: { apiVersion: "v1", kind: "ConfigMap", name: "settings", namespace: "apps" },
    approval: "compact",
    compactCardExpands: false,
    compact: ["ConfigMap apps/settings", "API version v1"],
    pendingText: ["ConfigMap apps/settings", "API version v1"],
    result: {
      apiVersion: "v1",
      kind: "ConfigMap",
      metadata: { name: "settings", namespace: "apps" },
      data: { mode: "safe" },
    },
    resultText: "ConfigMap apps/settings",
    mcpText: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: settings, namespace: apps}\ndata: {mode: safe}\n",
  },
  {
    name: "resources_list",
    arguments: { apiVersion: "v1", kind: "Pod", namespace: "apps", labelSelector: "app=web" },
    result: { items: [{ Name: "web-0", Namespace: "apps", Ready: "1/2", Status: "CrashLoopBackOff", Restarts: 2 }] },
    resultText: "CrashLoopBackOff",
    compactCardExpands: false,
    mcpText:
      "NAMESPACE   APIVERSION   KIND   NAME    READY   STATUS             RESTARTS   AGE   LABELS\napps        v1           Pod    web-0   1/2     CrashLoopBackOff   2          4m    app=web\n",
  },
  {
    name: "resources_delete",
    arguments: { apiVersion: "v1", kind: "Pod", name: "web-0", namespace: "apps", gracePeriodSeconds: 0 },
    result: "Resource deleted successfully",
    resultText: "Deletion accepted",
  },
  {
    name: "pods_get",
    arguments: { name: "web-0", namespace: "apps" },
    result:
      'apiVersion: v1\nkind: Pod\nmetadata:\n  name: web-0\n  namespace: apps\nstatus:\n  phase: Running\n  conditions:\n  - type: Ready\n    status: "False"\n  containerStatuses:\n  - name: main\n    ready: true\n    restartCount: 0\n  - name: worker\n    ready: false\n    restartCount: 2\n    state:\n      waiting:\n        reason: CrashLoopBackOff\n',
    resultText: "Not ready",
    compactCardExpands: false,
  },
  {
    name: "pods_log",
    arguments: { name: "web-0", namespace: "apps", container: "main", previous: true, tail: 100 },
    approval: "compact",
    compactCardExpands: false,
    compact: ["Pod apps/web-0", "container main", "previous run", "last 100 lines"],
    pendingText: ["Pod apps/web-0", "container main", "previous run", "last 100 lines"],
    result: "Starting web server\nListening on :8080\n",
    resultText: "Listening on :8080",
  },
  {
    name: "events_list",
    arguments: { namespace: "apps", fieldSelector: "type=Warning" },
    result:
      "# The following events (YAML format) were found:\n- InvolvedObject: {Kind: Pod, Name: web-0, apiVersion: v1}\n  Namespace: apps\n  Timestamp: 2026-10-12 03:01:00 +0000 UTC\n  Type: Warning\n  Reason: BackOff\n  Message: Back-off restarting failed container\n",
    resultText: "BackOff",
  },
  {
    name: "pods_list",
    arguments: { labelSelector: "app=web" },
    result:
      "NAMESPACE   APIVERSION   KIND   NAME    READY   STATUS             RESTARTS   AGE   LABELS\napps        v1           Pod    web-0   1/2     CrashLoopBackOff   2          4m    app=web\n",
    resultText: "1/2 ready",
  },
  {
    name: "namespaces_list",
    arguments: { fieldSelector: "status.phase=Active" },
    result:
      "APIVERSION   KIND        NAME       STATUS   AGE   LABELS\nv1           Namespace   app-team   Active   4m    kubernetes.io/metadata.name=app-team\n",
    resultText: "Active",
  },
  {
    name: "projects_list",
    arguments: {},
    result:
      "- apiVersion: project.openshift.io/v1\n  kind: Project\n  metadata: {name: app-team}\n  status: {phase: Active}\n",
    resultText: "Project app-team",
    compactCardExpands: false,
  },
  {
    name: "nodes_log",
    arguments: { name: "worker-1", query: "kubelet", tailLines: 80 },
    approval: "compact",
    compactCardExpands: false,
    compact: ["Node worker-1", "kubelet", "Last 80 lines"],
    pendingText: ["Node worker-1", "kubelet", "Last 80 lines"],
    result: "2026-10-12T03:00:00Z Pod sync complete\n2026-10-12T03:00:01Z Node status reported\n",
    resultText: "Node status reported",
  },
  {
    name: "nodes_stats_summary",
    arguments: { name: "worker-1" },
    result:
      '{"node": {"nodeName": "worker-1", "cpu": {"time": "2026-10-12T03:00:00Z", "usageNanoCores": 280000000}, "memory": {"time": "2026-10-12T03:00:00Z", "usageBytes": 536870912, "workingSetBytes": 268435456}}}',
    resultText: "0.28 cores",
    compactCardExpands: false,
  },
  {
    name: "nodes_top",
    arguments: { label_selector: "pool=workers" },
    result:
      "NAME       CPU(cores)   CPU(%)   MEMORY(bytes)   MEMORY(%)\nworker-1   280m         7%       512Mi           12%\n",
    resultText: "Memory 512Mi (12%)",
  },
  {
    name: "pods_top",
    arguments: { namespace: "apps", all_namespaces: false, label_selector: "app=web" },
    result: "NAMESPACE   NAME    CPU(cores)   MEMORY(bytes)\napps        web-0   40m          192Mi\n",
    resultText: "Memory 192Mi",
  },
  {
    name: "configuration_view",
    arguments: { minified: true },
    result:
      "apiVersion: v1\nkind: Config\ncurrent-context: staging\ncontexts:\n- name: staging\n  context: {cluster: staging-cluster, namespace: apps}\n",
    resultText: "staging-cluster",
    compactCardExpands: false,
  },
  {
    name: "pods_run",
    approval: "compact",
    compact: ["Expose TCP port 8080 through a ClusterIP Service."],
    async checkCompact(sidebar) {
      await expect(sidebar).not.toContainText("OpenShift Route");
    },
    arguments: { name: "preview-web", namespace: "apps", image: "registry.example.test/web:v1", port: 8080 },
    result:
      "# The following resources (YAML) have been created or updated successfully\n- apiVersion: v1\n  kind: Pod\n  metadata: {name: preview-web, namespace: apps}\n  status: {phase: Pending}\n- apiVersion: v1\n  kind: Service\n  metadata: {name: preview-web, namespace: apps}\n",
    resultText: "Pod applied",
    compactCardExpands: false,
  },
  {
    name: "resources_scale",
    approval: "compact",
    arguments: { apiVersion: "apps/v1", kind: "Deployment", name: "web", namespace: "apps", scale: 0 },
    result:
      "# Current resource scale (YAML) is below\napiVersion: autoscaling/v1\nkind: Scale\nmetadata: {name: web, namespace: apps}\nspec: {replicas: 0}\nstatus: {replicas: 2}\n",
    resultText: "Observed replicas · 2",
    compactCardExpands: false,
  },
]);
