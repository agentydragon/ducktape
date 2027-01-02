import type { ListStoragePoolsResponse, StoragePool } from "../../controlplane/environments/api/environment_service_pb";

export async function* storagePools(
  read: (afterUid: string) => Promise<ListStoragePoolsResponse>
): AsyncGenerator<StoragePool> {
  let afterUid = "";
  do {
    const page = await read(afterUid);
    yield* page.pools;
    afterUid = page.nextAfterUid;
  } while (afterUid);
}
