/** Mock retained volumes and storage pools. */
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  EnvironmentService,
  KubernetesVolumeState as State,
  VolumeSchema,
} from "../../../controlplane/environments/api/environment_service_pb";
import { VolumeLayout, VolumePurpose } from "../../../proto/volume_pb";
import { rpcRoute, UNANSWERED, type Route } from "../../testing/fetch_mock";
import { liveRpcWatch, publishStreams } from "../../testing/network";
import { SceneFlags } from "../../testing/scene_flags";
import { requiredEnvironment } from "./environment_inventory";

export const volumeFlags: SceneFlags<"volumeStreamDropped"> = new SceneFlags();

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

const retainedVolumes = [
  {
    poolUid: "test-pool-uid",
    backing: { case: "kubernetes" as const, value: { storageClass: "hdd", claimUid: "claim-1", state: State.BOUND } },
    uid: "98f6fba0-f271-4533-a721-b15667023ab1",
    identityUid: "identity-referenced-identity",
    purpose: VolumePurpose.WORKSPACE,
    capacityBytes: 107374182400n,
    layout: VolumeLayout.DIRECTORY_TREE,
  },
  {
    poolUid: "test-fast-pool-uid",
    backing: { case: "kubernetes" as const, value: { storageClass: "ssd", claimUid: "claim-2", state: State.BOUND } },
    uid: "de124a9d-f271-4533-a721-b15667023ab2",
    purpose: VolumePurpose.HARNESS_STORE,
    capacityBytes: 10737418240n,
    layout: VolumeLayout.DIRECTORY_TREE,
    environmentUid: requiredEnvironment("ready-environment").uid,
    identityUid: "identity-environment-policy-identity",
  },
  {
    poolUid: "test-fast-pool-uid",
    backing: { case: "kubernetes" as const, value: { storageClass: "ssd", claimUid: "claim-3", state: State.BOUND } },
    uid: "fc25c091-bb49-4553-8bed-f4d704ed26c5",
    purpose: VolumePurpose.HARNESS_STORE,
    capacityBytes: 10737418240n,
    layout: VolumeLayout.RAW_DISK_IMAGE,
    identityUid: "identity-referenced-identity",
  },
  // Kept for the archived Session in dispatcher_inventory_fixtures.ts, so Delete unused leaves it out until chosen.
  {
    poolUid: "test-fast-pool-uid",
    backing: { case: "kubernetes" as const, value: { storageClass: "ssd", claimUid: "claim-4", state: State.BOUND } },
    uid: "7b1d9e42-6c3a-4f15-9e8d-2a4b6c8d0e13",
    identityUid: "identity-referenced-identity",
    purpose: VolumePurpose.HARNESS_STORE,
    capacityBytes: 5368709120n,
    layout: VolumeLayout.DIRECTORY_TREE,
  },
  // Its claim is gone, so no launch can mount it.
  {
    poolUid: "test-fast-pool-uid",
    backing: { case: "kubernetes" as const, value: { storageClass: "ssd", claimUid: "claim-5", state: State.MISSING } },
    uid: "0a5e7c31-9d2b-4e6f-8a1c-3b5d7f9e1c25",
    identityUid: "identity-referenced-identity",
    purpose: VolumePurpose.HARNESS_STORE,
    capacityBytes: 5368709120n,
    layout: VolumeLayout.DIRECTORY_TREE,
  },
].map((volume) => create(VolumeSchema, volume));

/** Add attached retained volumes for a delete preview without changing other scenes. */
export function addAttachedTestVolumes(environment: string, count: number): void {
  const environmentUid = requiredEnvironment(environment).uid;
  for (let index = 0; index < count; index++) {
    retainedVolumes.push(
      create(VolumeSchema, {
        ...retainedVolumes[0],
        uid: `0a60b${String(index + 1).padStart(3, "0")}-9d2b-4e6f-8a1c-3b5d7f9e1d26`,
        environmentUid,
        purpose: index % 2 ? VolumePurpose.HARNESS_STORE : VolumePurpose.WORKSPACE,
      })
    );
  }
}

let nextPoolRead: (() => Promise<bigint> | typeof UNANSWERED) | undefined;
let finishPoolRead: ((bytes: bigint) => void) | undefined;

export function delayNextPoolRead({ forScreenshot = false }: { forScreenshot?: boolean } = {}): void {
  nextPoolRead = forScreenshot
    ? () => UNANSWERED
    : () =>
        new Promise((resolve) => {
          finishPoolRead = resolve;
        });
}

export function finishDelayedPoolRead(bytes: bigint): void {
  if (!finishPoolRead) throw new Error("No delayed pool read");
  finishPoolRead(bytes);
  finishPoolRead = undefined;
}

export function failNextPoolRead(): void {
  nextPoolRead = () => fail(Code.Unavailable, "Test pool read failed");
}

const caughtUp = { frame: { case: "caughtUp", value: {} } } as const;

export const volumeRoutes: Route[] = [
  rpcRoute(EnvironmentService.method.watchVolumes, (_input, signal) => {
    if (volumeFlags.droppedBefore("volumeStreamDropped", EnvironmentService.method.watchVolumes))
      fail(Code.Unavailable, "the harness dropped this stream");
    let previous = new Set(retainedVolumes.map((v) => v.uid));
    return liveRpcWatch(
      EnvironmentService.method.watchVolumes,
      [...retainedVolumes.map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp],
      () => {
        const current = new Set(retainedVolumes.map((v) => v.uid));
        const removed = [...previous]
          .filter((uid) => !current.has(uid))
          .map((uid) => ({ frame: { case: "removed" as const, value: { uid } } }));
        previous = current;
        return [...removed, ...retainedVolumes.map((value) => ({ frame: { case: "upsert" as const, value } }))];
      },
      signal,
      volumeFlags.has("volumeStreamDropped")
    );
  }),
  rpcRoute(EnvironmentService.method.listStoragePools, async () => {
    const read = nextPoolRead;
    nextPoolRead = undefined;
    const result = read?.();
    if (result === UNANSWERED) return result;
    const buildsBytes = await result;
    return {
      pools: [
        { uid: "test-pool-uid", name: "builds", storageClass: "hdd", ceilingBytes: 200n << 30n },
        { uid: "test-fast-pool-uid", name: "fast", storageClass: "ssd", ceilingBytes: undefined },
      ].map(({ uid, name, storageClass, ceilingBytes }) => ({
        uid,
        name,
        spec: { backend: { case: "kubernetes" as const, value: { storageClass } }, ceilingBytes },
        requestedBytes:
          (name === "builds" ? buildsBytes : undefined) ??
          retainedVolumes.reduce((sum, v) => (v.poolUid === uid ? sum + v.capacityBytes : sum), 0n),
      })),
    };
  }),
  rpcRoute(EnvironmentService.method.createVolume, ({ uid, purpose, layout, capacityBytes, poolUid, identityUid }) => {
    if (capacityBytes > 64n << 30n) return fail(Code.ResourceExhausted, "Pool capacity exceeded");
    const volume = create(VolumeSchema, {
      uid,
      purpose,
      layout,
      capacityBytes,
      poolUid,
      identityUid,
      backing: {
        case: "kubernetes",
        value: { storageClass: "test-storage", claimUid: "created-claim", state: State.PENDING },
      },
    });
    retainedVolumes.push(volume);
    publishStreams(EnvironmentService.method.watchVolumes);
    return { volume };
  }),
  rpcRoute(EnvironmentService.method.deleteVolume, ({ uid }) => {
    const index = retainedVolumes.findIndex((v) => v.uid === uid);
    if (index === -1 || retainedVolumes[index]!.environmentUid)
      throw new ConnectError("Volume unavailable", Code.Aborted);
    retainedVolumes.splice(index, 1);
    publishStreams(EnvironmentService.method.watchVolumes);
    return {};
  }),
];
