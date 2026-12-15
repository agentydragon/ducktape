# SeaweedFS heartbeat stalls during vacuum

[Ducktape #24930](https://github.com/agentydragon/ducktape/issues/24930) tracks the loss of an entire HDD volume server from the master's topology during compaction.

## What blocks

In SeaweedFS 4.55, the [sender](https://github.com/seaweedfs/seaweedfs/blob/4.55/weed/server/volume_grpc_client_to_master.go#L498-L504) builds its heartbeat synchronously. [CollectHeartbeat](https://github.com/seaweedfs/seaweedfs/blob/4.55/weed/storage/store.go#L639-L644) walks the volumes. Each [collectStatus](https://github.com/seaweedfs/seaweedfs/blob/4.55/weed/storage/volume.go#L497-L509) takes a read lock. [CommitCompact](https://github.com/seaweedfs/seaweedfs/blob/4.55/weed/storage/volume_vacuum.go#L191-L265) holds the corresponding write lock across the [file swap](https://github.com/seaweedfs/seaweedfs/blob/4.55/weed/storage/volume_vacuum.go#L322-L347) and reload. A slow data disk can therefore stall the sender even with a separate system disk.

The [master's deadline](https://github.com/seaweedfs/seaweedfs/blob/4.55/weed/server/master_grpc_server.go#L156-L202) runs from the last heartbeat it received. A commit can overlap enough of the 15-second window to cause eviction even if the commit itself takes less than 15 seconds.

## Observations

Times below are UTC. We sampled the same HDD volume server every two seconds for 25 samples per run on December 15, 2026. The master logged commits separately for each replica. The table covers only the profiled replica.

At 09:14:43 the same goroutine dump showed these two stacks, abbreviated from leaf to caller. The sender was waiting for a read lock while the vacuum worker was inside a rename.

```text
sync.runtime_SemacquireRWMutexR
sync.(*RWMutex).RLock
storage.(*Volume).collectStatus
storage.(*Volume).ToVolumeInformationMessage
storage.(*Store).CollectHeartbeat
server.(*VolumeServer).doHeartbeatWithRetry

syscall.Renameat
syscall.Rename
os.rename.func1
os.ignoringEINTR
os.rename
os.Rename
storage.(*Volume).finishCompactSwap
storage.(*Volume).applyCompactSwap
storage.(*Volume).CommitCompact
storage.(*Store).CommitCompactVolume
server.(*VolumeServer).VacuumVolumeCommit
```

At 09:16:12 the second run also caught a rename in the swap. The heartbeat sender was in its select loop. A sample can miss a short wait. Neither stack sample measures the duration of a lock hold or identifies the lock address.

| Commit interval (UTC)     | Duration | Sender samples waiting in collectStatus | Process CPU seconds | Mean read / write ms |
| ------------------------- | -------: | --------------------------------------: | ------------------: | -------------------: |
| 09:14:41.764–09:14:45.192 |  3.428 s |                                 1 of 25 |                0.65 |            180 / 285 |
| 09:16:11.810–09:16:14.556 |  2.746 s |                                 0 of 25 |                0.90 |           111 / 1007 |

CPU and device statistics cover the full sample windows (49 and 48 seconds respectively). Both pairs passed index checks before and after vacuum. All four replicas ended writable with zero deleted bytes. Neither run caused a heartbeat timeout.

Earlier that day, the same server began a commit at 06:39:44.057 UTC. The master reported `no heartbeat for 15s` at 06:39:54.639, unregistered the server at 06:39:54.652 and recorded commit completion at 06:39:55.285. The server rejoined at 06:39:56.314. No goroutine dump exists for that incident.

The controlled runs establish that heartbeat collection can block during a swap. The earlier timeout is consistent with that mechanism. To test causality, hold a volume write lock across several heartbeat periods in an isolated regression test and check both heartbeat delivery and master membership. A fix should keep reporting the volume while its statistics are unavailable.

## Capture

Run [capture.sh](capture.sh) inside the affected volume container. It only reads local endpoints and counters. The 4.55 volume process served Go profiles on its metrics port without an extra debug listener. Check access locally and keep the endpoint private.

```sh
kubectl -n seaweedfs exec -i "$pod" -c volume -- sh -s -- 25 < debug/seaweedfs_heartbeat_stalls/capture.sh
```

Each UTC timestamp starts a sample. The script sleeps two seconds between samples. It prints cumulative completed reads, read milliseconds, completed writes and write milliseconds for the data device, followed by process CPU seconds and selected goroutine states and symbols. Divide the change in write milliseconds by the change in completed writes for mean write latency. These counters include all activity on that device. They cannot time a particular rename.

Start before an automatic vacuum, or use a single approved volume during maintenance. For a manual run, check free space on both servers, two writable replicas with matching placement and a clean simulation in both directions. Stop on any discrepancy, including warnings about absent needles. In a locked weed shell, inspect the result of the first command before issuing the second.

```text
volume.check.disk -slow -syncDeleted -volumeId=<id>
volume.vacuum -collection=<collection> -volumeId=<id> -garbageThreshold=0.30
```

Release the shell lock. Compare the master’s commit start and finish, heartbeat timeout and registration events with both volume logs and the samples. Verify both indexes again and check deleted bytes. Avoid inducing a failure with artificial disk load on a live server.
