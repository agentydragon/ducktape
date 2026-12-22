"""Background migration settings for service tests."""

from google.protobuf.duration_pb2 import Duration

from agentplane.postgres.background import runner_pb2


def runner() -> runner_pb2.Runner:
    return runner_pb2.Runner(
        lease=Duration(seconds=60),
        lock_timeout=Duration(seconds=1),
        batch_delay=Duration(),
        pass_delay=Duration(),
        poll=Duration(seconds=1),
        max_retained_wal_bytes=1 << 30,
        status_interval=Duration(seconds=1),
    )
