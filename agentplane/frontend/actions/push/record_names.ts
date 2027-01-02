import { AppService } from "../../../app/api/app_service_pb";
import { EnvironmentService } from "../../../controlplane/environments/api/environment_service_pb";
import { PolicyService } from "../../../policy/api/policy_service_pb";
import { storagePools } from "../../environments/storage_pool_pages";
import { binaryClient } from "../../transport/connect";
import type { RecordNames } from "../notifications/types";

// Optional display names must not redirect the browser on a 401.
const environments = binaryClient(EnvironmentService, "/upstream/environments", (input, init) => fetch(input, init));
const policy = binaryClient(PolicyService, "/upstream/policy", (input, init) => fetch(input, init));
const app = binaryClient(AppService, "/upstream/app", (input, init) => fetch(input, init));

/** Looks up the records one notification names, until `signal` aborts. A record that cannot be read goes by its ID. */
export function recordNames(signal: AbortSignal): RecordNames {
  const options = { signal };
  let threadTitles: Promise<ReadonlyMap<string, string> | undefined> | undefined;
  return {
    identityName: (uid) =>
      lookup(
        "Identity",
        async () => (await policy.getIdentity({ uid }, options)).identity?.identity?.name || undefined
      ),
    environmentName: (uid) =>
      lookup(
        "Environment",
        async () => (await environments.getEnvironment({ environmentUid: uid }, options)).environment?.name || undefined
      ),
    volume: (uid) => lookup("Volume", async () => (await environments.getVolume({ uid }, options)).volume),
    storagePoolName: (uid) =>
      lookup("Storage pool", async () => {
        for await (const pool of storagePools((afterUid) => environments.listStoragePools({ afterUid }, options))) {
          if (pool.uid === uid) return pool.name || undefined;
        }
        return undefined;
      }),
    threadTitle: async (id) => {
      threadTitles ??= lookup("Thread", async () => {
        const titles = new Map<string, string>();
        for await (const { frame } of app.watchOperatorThreadStates({}, options)) {
          if (frame.case === "caughtUp") return titles;
          if (frame.case === "reconnectRequired") return undefined;
          if (frame.case === "upsert") titles.set(frame.value.threadId, frame.value.title);
        }
        return undefined;
      });
      return (await threadTitles)?.get(id) || undefined;
    },
    sessionTitle: (id) =>
      lookup(
        "Session",
        async () => (await app.getSessionMetadata({ sessionId: id }, options)).metadata?.name || undefined
      ),
  };
}

async function lookup<T>(kind: string, read: () => Promise<T | undefined>): Promise<T | undefined> {
  try {
    return await read();
  } catch (error) {
    console.warn(`Could not look up the ${kind} a notification names; showing its ID`, error);
    return undefined;
  }
}
