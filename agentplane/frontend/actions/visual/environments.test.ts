import {
  EnvironmentService,
  KubernetesVolumeState,
  OperatingMode,
  ReadinessState,
  ResumeOutcome,
} from "../../../controlplane/environments/api/environment_service_pb";
import { VolumeLayout, VolumePurpose } from "../../../proto/volume_pb";
import { presentations, rpcExample } from "./presentation_cases";

const methods = EnvironmentService.method;
const readyPod = {
  name: "review-box",
  uid: "environment-1",
  configuration: { spec: { backend: { case: "kubernetesPod", value: {} } } },
  observedState: { operatingMode: OperatingMode.RUNNING, readiness: { state: ReadinessState.READY } },
} as const;

presentations("environments", [
  rpcExample(methods.listEnvironments, {
    scopedRead: true,
    compact: ["Up to 12 environments"],
    arguments: { limit: 12 },
    result: { items: [readyPod] },
    resultText: "Pod",
    compactCardExpands: false,
  }),
  rpcExample(methods.getEnvironment, {
    scopedRead: true,
    compact: ["Environment environm"],
    arguments: { environmentUid: "environment-1" },
    result: { environment: readyPod },
    resultText: "Pod",
    compactCardExpands: false,
  }),
  rpcExample(methods.listVolumes, {
    scopedRead: true,
    compact: ["Retained volumes"],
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
    resultText: "Attached to environment UID environment-1",
    compactCardExpands: false,
  }),
  rpcExample(methods.resumeEnvironment, {
    arguments: { environmentUid: "environment-1", resumeToken: "recorded-token" },
    result: { environmentUid: "environment-1", outcome: ResumeOutcome.REQUESTED },
    resultText: "Resume requested",
  }),
]);
