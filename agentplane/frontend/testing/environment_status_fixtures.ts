import {
  acknowledgedQuiescingLifecycleFixture,
  runtimeDiagnosticsFixture,
} from "../environments/testing/runtime_diagnostics";
import { create } from "@bufbuild/protobuf";
import { timestampAgo } from "./clock";
import {
  EnvironmentService,
  EnvironmentResourceWarning_Reason,
  WatchEnvironmentResourcesResponseSchema,
  ResourceStatus,
  type EnvironmentDescriptor,
  type WatchEnvironmentResourcesResponse,
} from "../../controlplane/environments/api/environment_service_pb";
import { Harness, ProcessState } from "../../proto/session_pb";
import {
  environmentByUid,
  POD_RUNTIME,
  POD_EXECUTOR,
  EGRESS_SIDECAR,
} from "../environments/testing/environment_inventory";
import { rpcRoute } from "./fetch_mock";
import { rpcWatch } from "./network";
import type { RpcRoute } from "./connect_fetch";

export const VM_SIDECARS: string[] = [
  "virtiofs-state",
  "virtiofs-agentplane-environment-runtime-trust",
  "virtiofs-agentplane-environment-runtime-tls",
];
export function visualResources(environment: EnvironmentDescriptor): WatchEnvironmentResourcesResponse {
  const pod = environment.kubernetesDiagnostics?.pod;
  const environmentUid = environment.uid;
  if (pod?.status?.phase !== "Running") {
    return create(WatchEnvironmentResourcesResponseSchema, { environmentUid, status: ResourceStatus.UNAVAILABLE });
  }
  const sampledAt = timestampAgo(21_000);
  const mib = 1024n * 1024n;
  const gib = 1024n * mib;
  const vm = pod.ownerReferences.some(({ kind }) => kind === "VirtualMachineInstance");
  const container = (label: string, used: bigint, limit?: bigint, low = false) => {
    const id = `container/${label}`;
    return {
      id,
      label,
      sampledAt,
      resource: {
        case: "containerMemory" as const,
        value: { container: label, incarnationUid: pod.uid, workingSetBytes: used, limitBytes: limit },
      },
      warning: low ? { resourceId: id, label, reason: EnvironmentResourceWarning_Reason.LOW_MEMORY } : undefined,
    };
  };
  const backing = (role: "state" | "workspace", availableBytes: bigint, low = false) => {
    const id = `volume/${role}`;
    const label = `${role === "workspace" ? "Workspace" : "State"} backing filesystem`;
    return {
      id,
      label,
      sampledAt,
      resource: {
        case: "backingFilesystem" as const,
        value: {
          pvcUid: `${environmentUid}-${role}-pvc`,
          capacityBytes: 10n * gib,
          availableBytes,
          inodesTotal: 655360n,
          inodesFree: low ? 36840n : 592610n,
        },
      },
      warning: low ? { resourceId: id, label, reason: EnvironmentResourceWarning_Reason.LOW_DISK_SPACE } : undefined,
    };
  };
  return create(WatchEnvironmentResourcesResponseSchema, {
    environmentUid,
    status: ResourceStatus.AVAILABLE,
    readings: vm
      ? [
          container("compute", 6n * gib),
          container(EGRESS_SIDECAR, 36n * mib, 128n * mib),
          ...VM_SIDECARS.map((name) => container(name, 24n * mib)),
          {
            id: "guest/memory",
            label: "Guest RAM",
            sampledAt,
            resource: {
              case: "guestMemory",
              value: {
                runtimeBootId: "visual-guest-boot",
                totalBytes: 8n * gib,
                availableBytes: gib,
              },
            },
            warning: {
              resourceId: "guest/memory",
              label: "Guest RAM",
              reason: EnvironmentResourceWarning_Reason.LOW_MEMORY,
            },
          },
          {
            id: "guest/fs/state/workspaces",
            label: "Guest workspace",
            sampledAt,
            resource: {
              case: "guestFilesystem",
              value: {
                runtimeBootId: "visual-guest-boot",
                mount: "/state/workspaces",
                capacityBytes: 10n * gib,
                availableBytes: 6n * gib,
              },
            },
          },
          backing("state", 7n * gib),
        ]
      : [
          container(POD_RUNTIME, 794n * mib, 4n * gib),
          container(POD_EXECUTOR, 3700n * mib, 4n * gib, true),
          container(EGRESS_SIDECAR, 36n * mib, 128n * mib),
          backing("state", 7n * gib),
          backing("workspace", 700n * mib, true),
        ],
  });
}

export function statusRoutes(): RpcRoute[] {
  return [
    rpcRoute(EnvironmentService.method.watchEnvironmentResources, (input, signal) => {
      const environment = environmentByUid(input.environmentUid);
      return rpcWatch(environment ? [visualResources(environment)] : [], signal);
    }),
    rpcRoute(EnvironmentService.method.watchRuntimeDiagnostics, (input, signal) =>
      rpcWatch(
        [
          {
            diagnostics: runtimeDiagnosticsFixture(environmentByUid(input.environmentUid)!.uid, {
              environmentRuntimeBootId: "visual-runner-boot-01",
              lifecycle: acknowledgedQuiescingLifecycleFixture({
                generation: 3n,
                sessionId: "ready-session",
                journalSealUid: "visual-incarnation-01",
                journalSealCursor: 19n,
                acknowledgementCursor: 18n,
              }),
              processes: [
                {
                  processId: "visual-claude-process-01",
                  pid: 18001n,
                  harness: Harness.CLAUDE,
                  state: ProcessState.RUNNING,
                  assignedSessionIds: ["ready-session"],
                },
              ],
            }),
          },
        ],
        signal
      )
    ),
  ];
}
