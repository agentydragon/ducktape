import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useMemo } from "react";

import type { StoragePool } from "../../controlplane/environments/api/environment_service_pb";
import { listStoragePools } from "./client";

type PoolReservation = readonly [poolUid: string, volumeUid: string];

type StoragePoolInventory = {
  pools: UseQueryResult<StoragePool[]>;
  poolNames: ReadonlyMap<string, string> | undefined;
};

export function useStoragePoolInventory(reservations?: readonly PoolReservation[]): StoragePoolInventory {
  const pools = useQuery({
    queryKey: ["storage-pool-inventory", reservations],
    queryFn: listStoragePools,
    gcTime: 0,
    staleTime: 0,
  });
  const poolNames = useMemo(
    () => (pools.isSuccess ? new Map(pools.data.map((pool) => [pool.uid, pool.name])) : undefined),
    [pools.data, pools.isSuccess]
  );
  return { pools, poolNames };
}

export function poolLabel(uid: string, poolNames: ReadonlyMap<string, string> | undefined): string {
  return poolNames?.get(uid) ?? (poolNames ? "Unknown pool · " : "Pool UID · ") + uid;
}
