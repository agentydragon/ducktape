import { expect } from "playwright/test";
import {
  EnvironmentService,
  KubernetesVolumeState,
  OperatingMode,
  ReadinessState,
  ResumeOutcome,
} from "../../../controlplane/environments/api/environment_service_pb";
import { VolumeLayout, VolumePurpose } from "../../../proto/volume_pb";
import { visual } from "../../../../testing/frontend_visual/visual_page";
import { workspacePool } from "./environment_fixtures";
import { mountExample, presentations, rpcExample } from "./presentation_cases";

const methods = EnvironmentService.method;
const readyPod = {
  name: "review-box",
  uid: "environment-1",
  configuration: { spec: { backend: { case: "kubernetesPod", value: {} } } },
  observedState: { operatingMode: OperatingMode.RUNNING, readiness: { state: ReadinessState.READY } },
} as const;
const pendingWorkspaceVolume = {
  uid: "new-workspace",
  identityUid: "example-identity",
  capacityBytes: 21474836480n,
  poolUid: workspacePool.uid,
  purpose: VolumePurpose.WORKSPACE,
  layout: VolumeLayout.DIRECTORY_TREE,
};
const workspaceVolumePreview = `A 20.0 GiB workspace volume for example- in storage pool ${workspacePool.name}. Layout: DIRECTORY_TREE.`;
const workspaceStoragePool = {
  uid: "b8ea2c90-5a01-4e87-91c6-d64b69b9a8e5",
  name: "test-workspace-pool",
  spec: {
    backend: { case: "kubernetes", value: { storageClass: "test-storage" } },
    ceilingBytes: 107374182400n,
  },
  requestedBytes: 21474836480n,
} as const;
const pendingStoragePoolLookup = rpcExample(methods.getStoragePool, {
  copy: { title: "Check workspace capacity", description: "Read the workspace pool before allocating a volume." },
  scopedRead: true,
  compact: ["test-workspace-pool"],
  arguments: { name: workspaceStoragePool.name },
  result: { pool: workspaceStoragePool },
  resultText: "Requested 20.0 GiB. Ceiling 100.0 GiB.",
  compactCardExpands: false,
});
const pendingStoragePoolInventory = rpcExample(methods.listStoragePools, {
  copy: { title: "Find a pool for the build", description: "Read the available storage pools." },
  scopedRead: true,
  compact: ["All storage pools"],
  arguments: { afterUid: "3320bbe9-5aa7-4feb-92f1-bbb451f8a38f" },
  result: { pools: [workspaceStoragePool] },
  resultText: "test-workspace-pool",
  compactCardExpands: false,
});

presentations("environments", [
  rpcExample(methods.listEnvironments, {
    scopedRead: true,
    compact: ["All eligible environments"],
    arguments: { limit: 12 },
    result: { items: [readyPod] },
    resultText: "Pod",
    compactCardExpands: false,
  }),
  rpcExample(methods.getEnvironment, {
    scopedRead: true,
    compact: ["environm"],
    arguments: { environmentUid: "environment-1" },
    result: { environment: readyPod },
    resultText: "Pod",
    compactCardExpands: false,
  }),
  rpcExample(methods.getEnvironmentByName, {
    copy: { title: "Find the review worker", description: "Look up the named worker before reading its state." },
    scopedRead: true,
    compact: [readyPod.name],
    arguments: { name: readyPod.name },
    result: { environment: readyPod },
    resultText: "Pod",
    compactCardExpands: false,
  }),
  rpcExample(methods.getEnvironmentIdentityRecord, {
    copy: { title: "Check the review worker's Identity", description: "Read the current workload Identity." },
    scopedRead: true,
    compact: ["environm"],
    arguments: { environmentUid: readyPod.uid },
    result: { identity: { uid: "test-identity", name: "review-worker" } },
    resultText: "review-worker",
    compactCardExpands: false,
  }),
  rpcExample(methods.getRuntimeDiagnostics, {
    copy: { title: "Inspect a slow review worker", description: "Read the running worker's Runtime snapshot." },
    scopedRead: true,
    compact: ["environm"],
    arguments: { environmentUid: readyPod.uid },
    result: {
      diagnostics: {
        environmentUid: readyPod.uid,
        incarnationUid: "test-incarnation",
        status: {
          environmentRuntimeBootId: "test-runtime",
          processes: [{ processId: "test-process", assignedSessionIds: ["test-session"] }],
        },
      },
    },
    resultText: "1 harness process",
    compactCardExpands: false,
  }),
  pendingStoragePoolLookup,
  pendingStoragePoolInventory,
  rpcExample(methods.listVolumes, {
    scopedRead: true,
    compact: ["All retained volumes"],
    arguments: {},
    result: {
      volumes: [
        {
          uid: "attached-workspace",
          purpose: VolumePurpose.WORKSPACE,
          layout: VolumeLayout.DIRECTORY_TREE,
          capacityBytes: 53687091200n,
          environmentUid: "environment-1",
          backing: {
            case: "kubernetes",
            value: { storageClass: "test-storage", claimUid: "claim-1", state: KubernetesVolumeState.BOUND },
          },
        },
        {
          uid: "missing-harness-store",
          purpose: VolumePurpose.HARNESS_STORE,
          layout: VolumeLayout.DIRECTORY_TREE,
          capacityBytes: 1073741824n,
          backing: {
            case: "kubernetes",
            value: { storageClass: "test-storage", claimUid: "claim-2", state: KubernetesVolumeState.MISSING },
          },
        },
      ],
      nextAfterUid: "missing-harness-store",
    },
    resultText: "Harness store of 1.0 GiB, not attached. Claim MISSING.",
    compactCardExpands: false,
  }),
  rpcExample(methods.getVolume, {
    scopedRead: true,
    compact: ["Details of attached."],
    arguments: { uid: "attached-workspace" },
    result: {
      volume: {
        uid: "attached-workspace",
        purpose: VolumePurpose.WORKSPACE,
        layout: VolumeLayout.DIRECTORY_TREE,
        capacityBytes: 53687091200n,
        environmentUid: "environment-1",
        poolUid: "test-pool",
        backing: {
          case: "kubernetes",
          value: { storageClass: "test-storage", claimUid: "claim-1", state: KubernetesVolumeState.BOUND },
        },
      },
    },
    resultText: "Workspace of 50.0 GiB, attached to",
    compactCardExpands: false,
  }),
  rpcExample(methods.createVolume, {
    arguments: pendingWorkspaceVolume,
    compact: [workspaceVolumePreview],
    approval: "compact",
    compactCardExpands: false,
    pendingText: [workspaceVolumePreview],
    checkCompact: async (sidebar) => {
      await expect(sidebar.getByRole("button", { name: /^Deny / })).toBeVisible();
      const pool = sidebar.getByRole("link", { name: workspacePool.name });
      await expect(pool).toHaveAttribute("href", `/volumes?pool=${workspacePool.uid}`);
      await expect(pool.locator("svg")).toBeVisible();
    },
    result: {
      volume: {
        ...pendingWorkspaceVolume,
        backing: {
          case: "kubernetes",
          value: { storageClass: "test-storage", state: KubernetesVolumeState.PROVISIONING },
        },
      },
    },
    resultText: "Workspace of 20.0 GiB, belonging to example-, not attached. Claim PROVISIONING.",
  }),
  rpcExample(methods.deleteVolume, {
    arguments: { uid: "unattached-workspace" },
    pendingText: ["Permanently deletes unattach and its data."],
    result: {},
    resultText: "Volume deleted.",
  }),
  rpcExample(methods.createEnvironment, {
    arguments: {
      name: "new-review-box",
      spec: {
        workspace: { source: { case: "volumeUid", value: "new-workspace" } },
        harnessStoreUid: "new-harness-store",
        backend: {
          case: "kubernetesPod",
          value: {
            nodeSelector: { "placement.test.example/node": "test-node" },
            resources: {
              requests: { cpu: "2", memory: "8Gi" },
              limits: { cpu: "4", memory: "16Gi", ephemeralStorage: "20Gi" },
            },
          },
        },
      },
      actingIdentityUid: "example-identity",
      wakeOnSend: true,
      idleSuspendAfter: { seconds: 1800n },
    },
    pendingText: [
      "A Pod acting as example-, requesting 2 CPU and 8Gi memory, limited to 4 CPU, 16Gi memory, and 20Gi ephemeral storage.",
      "It runs on a node matching placement.test.example/node=test-node.",
      "Its workspace is new-work.",
      "Its harness store is new-harn.",
      "It suspends after 30 minutes idle, and a new message resumes it.",
    ],
    result: { name: "new-review-box", uid: "environment-2" },
    resultText: "Created new-review-box.",
  }),
  rpcExample(methods.deleteEnvironment, {
    arguments: { environmentUid: "suspended-environment" },
    pendingText: ["Begins tearing down suspende. Its retained volumes become available afterwards."],
    result: {},
    resultText: "Teardown started.",
  }),
  rpcExample(methods.resumeEnvironment, {
    arguments: { environmentUid: "environment-1", resumeToken: "recorded-token" },
    result: { environmentUid: "environment-1", outcome: ResumeOutcome.REQUESTED },
    resultText: "REQUESTED",
  }),
]);

for (const fixture of [pendingStoragePoolLookup, pendingStoragePoolInventory]) {
  visual(`test_storage_pool_recorded_arguments[${fixture.name}]`, "both", async (page, capture, viewport) => {
    // Without a registered renderer, the same request uses the generic card.
    await mountExample(
      page,
      viewport.width,
      "environments",
      fixture.name,
      fixture.arguments,
      fixture.result,
      null,
      "",
      undefined,
      fixture.copy
    );
    const card = page.locator("[data-action-visual=sidebar]");
    await expect(card.getByRole("button", { name: /^Expand / })).toBeVisible();
    await expect(card.getByRole("button", { name: /^Approve / })).toHaveCount(0);
    await capture({ target: card, label: `environments.${fixture.name} · recorded-arguments card` });
  });
}
