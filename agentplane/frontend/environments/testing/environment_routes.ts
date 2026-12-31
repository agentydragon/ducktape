/** Mock Environment Service over `ENVIRONMENTS`. */
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  EnvironmentService,
  ResourceStatus,
  RuntimeAdmission,
  WatchEnvironmentResourceSummariesResponseSchema,
} from "../../../controlplane/environments/api/environment_service_pb";
import { identities } from "../../identities/testing/identities";
import { rpcRoute, UNANSWERED, type Route } from "../../testing/fetch_mock";
import { eventStream, liveRpcWatch, publishStreams, rpcWatch } from "../../testing/network";
import { SceneFlags } from "../../testing/scene_flags";
import { ENVIRONMENTS, environmentByUid, requiredEnvironment } from "./environment_inventory";
import { statusRoutes, visualResources } from "./environment_status_fixtures";

export const environmentFlags: SceneFlags<"inventoryWaiting" | "inventoryStreamDropped" | "watchStale"> =
  new SceneFlags();

const RETAINED_IDENTITY_RECORDS = new Map([["ready-environment", "environment-policy-identity"]]);

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

const caughtUp = { frame: { case: "caughtUp", value: {} } } as const;

export const environmentRoutes: Route[] = [
  rpcRoute(EnvironmentService.method.watchRuntimeAssignments, (_input, signal) =>
    rpcWatch(
      [
        {
          frame: {
            case: "upsert" as const,
            value: {
              environmentUid: requiredEnvironment("ready-environment").uid,
              environmentName: "ready-environment",
              generation: 12n,
              incarnationUid: "runtime-ready-environment-pod",
              host: "10.42.0.18",
              port: 7443,
              expectedPeerUri: "spiffe://agentplane.test/ns/environments/sa/ready-environment",
              admission: RuntimeAdmission.SERVING,
              acceptedBootId: "runtime-boot-12",
            },
          },
        },
        caughtUp,
      ],
      signal
    )
  ),
  rpcRoute(EnvironmentService.method.watchEnvironmentResourceSummaries, (input, signal) => {
    const { environmentUids } = input;
    return rpcWatch(
      [
        create(WatchEnvironmentResourceSummariesResponseSchema, {
          items: environmentUids.map((uid) => {
            const environment = environmentByUid(uid);
            if (!environment) return { environmentUid: uid, status: ResourceStatus.NOT_FOUND };
            const resources = visualResources(environment);
            return {
              environmentUid: uid,
              status: resources.status,
              warnings: resources.readings.flatMap(({ warning }) => (warning ? [warning] : [])),
            };
          }),
        }),
      ],
      signal
    );
  }),
  // The current WorkloadCredential record is independent of an Environment's configured Identity.
  rpcRoute(EnvironmentService.method.watchEnvironmentIdentityRecord, (input, signal) => {
    const environment = environmentByUid(input.environmentUid);
    if (!environment) return fail(Code.NotFound, "environment not found");
    const identityName = RETAINED_IDENTITY_RECORDS.get(environment.name);
    const identity = identityName ? identities.find((item) => item.identity?.name === identityName)?.identity : null;
    return rpcWatch([identity ? { identity: { name: identity.name, uid: identity.uid } } : {}], signal);
  }),
  // A Wake on message change stays in flight, so a scene can show the mark beside the checkbox.
  rpcRoute(EnvironmentService.method.setEnvironmentWakeOnSend, () => UNANSWERED),
  rpcRoute(EnvironmentService.method.setEnvironmentIdentity, (input) => {
    const environment = environmentByUid(input.environmentUid);
    if (!environment) return fail(Code.NotFound, "environment not found");
    if (environment.observedState?.stopStage !== "Stopped")
      return fail(Code.FailedPrecondition, "spec.identity changes only while nothing runs");
    const identity = input.actingIdentityUid
      ? identities.find((item) => item.identity?.uid === input.actingIdentityUid)?.identity
      : undefined;
    if (input.actingIdentityUid && !identity) return fail(Code.FailedPrecondition, "Expected the exact test Identity");
    if (identity?.name === "git-origin-identity") {
      environment.observedState.stopStage = "";
      publishStreams(EnvironmentService.method.watchEnvironment, environment.uid);
      return fail(Code.FailedPrecondition, "spec.identity changes only while nothing runs");
    }
    if (identity?.name === "credential-referenced-identity")
      return fail(Code.FailedPrecondition, "environment identity is still named by Sessions: session-001");
    environment.identityUid = identity?.uid;
    publishStreams(EnvironmentService.method.watchEnvironments);
    publishStreams(EnvironmentService.method.watchEnvironment, environment.uid);
    return {};
  }),
  [
    "GET",
    /^\/environment-uids\/[^/]+\/console\/stream$/,
    (_match, _query, signal) => eventStream("output", btoa("guest console output\r\n"), signal),
  ],
  rpcRoute(EnvironmentService.method.watchEnvironment, (input, signal) => {
    if (environmentFlags.droppedBefore("watchStale", EnvironmentService.method.watchEnvironment, input.environmentUid))
      fail(Code.Unavailable, "the harness dropped this stream");
    const frames = () => {
      const environment = environmentByUid(input.environmentUid);
      return environment ? [{ environment }] : [];
    };
    return liveRpcWatch(
      EnvironmentService.method.watchEnvironment,
      frames(),
      frames,
      signal,
      environmentFlags.has("watchStale"),
      input.environmentUid
    );
  }),
  rpcRoute(EnvironmentService.method.watchEnvironments, (_input, signal) => {
    if (environmentFlags.has("inventoryWaiting")) return rpcWatch([], signal);
    const dropped = environmentFlags.has("inventoryStreamDropped") ? "inventoryStreamDropped" : "watchStale";
    if (environmentFlags.droppedBefore(dropped, EnvironmentService.method.watchEnvironments))
      fail(Code.Unavailable, "the harness dropped this stream");
    const opening = [...ENVIRONMENTS.map((value) => ({ frame: { case: "upsert" as const, value } })), caughtUp];
    let previous = new Set(ENVIRONMENTS.map((environment) => environment.uid));
    const updates = () => {
      const current = new Set(ENVIRONMENTS.map((environment) => environment.uid));
      const removals = Array.from(previous, (uid) =>
        current.has(uid) ? null : { frame: { case: "removed" as const, value: { uid } } }
      ).filter((frame) => frame !== null);
      previous = current;
      return [
        ...removals,
        ...ENVIRONMENTS.map((environment) => ({ frame: { case: "upsert" as const, value: environment } })),
      ];
    };
    return liveRpcWatch(
      EnvironmentService.method.watchEnvironments,
      opening,
      updates,
      signal,
      environmentFlags.has(dropped)
    );
  }),
  rpcRoute(EnvironmentService.method.deleteEnvironment, (input) => {
    const environment = environmentByUid(input.environmentUid);
    if (!environment) return fail(Code.Aborted, "Environment changed");
    // The controller removes an Environment asynchronously; keep it in the watch until the test advances it.
    return {};
  }),
  ...statusRoutes(),
];
