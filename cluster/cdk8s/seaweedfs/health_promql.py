"""Shared SeaweedFS volume-server health queries for alerts and dashboards."""

from textwrap import dedent

MASTER_HEARTBEAT_STREAM_ERRORS_5M = (
    'sum(increase(SeaweedFS_master_received_heartbeats{namespace="seaweedfs",type="error"}[5m]))'
)
VOLUME_SERVER_MASTER_DISCONNECTIONS_1H = (
    'sum by (pod, address) (increase(SeaweedFS_volumeServer_master_disconnections{namespace="seaweedfs"}[1h]))'
)

VOLUME_SERVER_OOM_AGE_SECONDS_24H_RECORDING = "seaweedfs:volume_server_oom_last_24h_age_seconds"


# Join the latest termination timestamp to the OOM reason at each evaluation
# before taking the subquery maximum. Otherwise a newer non-OOM termination can
# be incorrectly paired with an older OOM reason from the same pod UID.
def _volume_server_oom_age_seconds(window: str, seconds: int) -> str:
    return dedent(
        f"""\
        (
          time() - max by (namespace, pod, uid) (
            max_over_time(
              (
                kube_pod_container_status_last_terminated_timestamp{{
                  namespace="seaweedfs", container="volume"
                }}
                and on (namespace, pod, uid, container)
                (
                  kube_pod_container_status_last_terminated_reason{{
                    namespace="seaweedfs", container="volume", reason="OOMKilled"
                  }} == 1
                )
              )[{window}:1m]
            )
          )
        ) < {seconds}
        """
    ).strip()


VOLUME_SERVER_OOM_AGE_SECONDS_24H = _volume_server_oom_age_seconds("24h", 24 * 3600)
