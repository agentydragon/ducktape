"""The shared guest configuration used by the VM fixture and its assertions."""

from agentplane.env import config_pb2

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

SUPERVISION_TEMPLATE = "environment-vm-supervision"
SUPERVISION_KERNEL_ARG = "agentplane.supervision-checks=1"
OOM_TEMPLATE = "environment-vm-codex-oom"

_MIB = 1024 * 1024
CPU_QUOTA_PERIOD_MICROS = 100_000
# Test memory budgets stay below staging while each native workload gets two emulated CPUs.
RESOURCES = config_pb2.GuestResources(
    guest_memory_bytes=1536 * _MIB,
    guest_vcpu_count=2,
    os_reserve_bytes=256 * _MIB,
    service_memory_high_bytes=1024 * _MIB,
    service_memory_max_bytes=1280 * _MIB,
    service_cpu_quota_micros=200_000,
    service_pids_max=1024,
    aggregate=config_pb2.ResourceLimits(
        cpu_quota_micros=200_000,
        memory_max_bytes=768 * _MIB,
        pids_max=768,
        read_bps=50 * _MIB,
        write_bps=20 * _MIB,
        read_iops=1000,
        write_iops=500,
    ),
    process=config_pb2.ResourceLimits(
        cpu_quota_micros=200_000,
        memory_max_bytes=512 * _MIB,
        pids_max=512,
        read_bps=50 * _MIB,
        write_bps=20 * _MIB,
        read_iops=1000,
        write_iops=500,
    ),
    executor=config_pb2.ResourceLimits(
        cpu_quota_micros=200_000,
        memory_max_bytes=128 * _MIB,
        pids_max=128,
        read_bps=50 * _MIB,
        write_bps=20 * _MIB,
        read_iops=1000,
        write_iops=500,
    ),
    executor_workload=config_pb2.ResourceLimits(
        cpu_quota_micros=200_000,
        memory_max_bytes=128 * _MIB,
        pids_max=64,
        read_bps=50 * _MIB,
        write_bps=20 * _MIB,
        read_iops=1000,
        write_iops=500,
    ),
)
