"""VM Environment scenarios on hosted KVM or managed QEMU emulation."""

load("//agentplane/system_tests/k3s:defs.bzl", "K3S_PERSISTENCE_PROPERTIES", "K3S_TAGS", "KUBEVIRT_STOPPED_RECYCLING_KEY", "KVM_EXEC_PROPERTIES", "VM_DIAGNOSTICS_OFF", "k3s_fixture", "k3s_recycling_key")
load("//devinfra/python:defs.bzl", "py_test")

def vm_test(
        name,
        pool = "kvm-vm",
        recycle = False,
        retain_k3s = True,
        guest_root_host_disk = False,
        tags = [],
        suite = "//agentplane/system_tests/suites:test_vm.py",
        extra_deps = []):
    """Use a hosted pool for hardware acceleration, or pool=None for the managed TCG control.

    With recycle, retain_k3s=False stops k3s at teardown and retains a certified API with the image store.
    A running KubeVirt baseline exceeds the KVM workers' 2 GiB paused-runner cap and is never reused.
    guest_root_host_disk attaches the guest root as a read-only host disk instead of importing its
    containerDisk (agentplane/system_tests/vm/guest_root.py).
    """
    manifests = "//agentplane/system_tests/suites:vm_native_host_root_manifests.json" if guest_root_host_disk else "//agentplane/system_tests/suites:vm_native_manifests.json"
    image_manifest = "//agentplane/system_tests/suites:vm_native_host_root_image_manifest" if guest_root_host_disk else "//agentplane/system_tests/suites:vm_native_image_manifest"
    guest_root_data = ["//agentplane/system_tests/vm/guest:root_erofs"] if guest_root_host_disk else []
    guest_root_environment = {
        "VM_GUEST_ROOT_DISK_RLOCATION": "$(rlocationpath //agentplane/system_tests/vm/guest:root_erofs)",
    } if guest_root_host_disk else {}
    recycling_properties = {}
    recycling_environment = {}
    if recycle:
        recycling_properties = {
            "test.recycle-runner": "true",
            # Keep running and stopped baseline families separate.
            "test.runner-recycling-key": "kvm-docker-spike-ext4-reclaim-v1-" + k3s_recycling_key(vm = True) if retain_k3s else KUBEVIRT_STOPPED_RECYCLING_KEY,
            "test.runner-recycling-max-wait": "5s",
            "test.env-overrides": "AGENTPLANE_K3S_EXECUTOR_PERSISTENCE=1,AGENTPLANE_K3S_DATA_DIR=/var/lib/k3s-recycled",
        }
        recycling_environment = {
            "AGENTPLANE_K3S_RETAIN_RUNNING": "1" if retain_k3s else "0",
            "PYTEST_PLUGINS": "agentplane.system_tests.k3s.recycling_probe",
            "K3S_RECYCLING_DISK_RLOCATION": "$(rlocationpath //agentplane/system_tests/k3s:recycling_data_disk)",
        }

    if pool:
        properties = {
            "dockerNetwork": "bridge",
            "test.EstimatedCPU": "4",
            "test.EstimatedFreeDiskBytes": "30GB",
            # Both KubeVirt cases passed with a 5 GiB cap and swap disabled:
            # https://app.buildbuddy.io/invocation/3019fd35-3795-41dd-823f-2714ae254ef8
            # At 4 GiB both failed and the test cgroup recorded 79 s of full memory stalls:
            # https://app.buildbuddy.io/invocation/7ff14002-8aac-4ec0-adc0-0ee5f306b5e6
            "test.EstimatedMemory": "5GiB",
        } | KVM_EXEC_PROPERTIES | {"test.Pool": pool} | recycling_properties
    else:
        # The two routes share one PyCompile output. Scope VM sizing to TestRunner
        # so the compiler sees identical execution properties for both targets.
        properties = K3S_PERSISTENCE_PROPERTIES | {
            "dockerNetwork": "bridge",
            "test.EstimatedComputeUnits": "8",
            "test.EstimatedFreeDiskBytes": "50GB",
            "test.runner-recycling-key": k3s_recycling_key(vm = True),
        }

    fixture = k3s_fixture(manifests = manifests, images = image_manifest, kubevirt = True)
    py_test(
        name = name,
        size = "enormous",
        srcs = [suite],
        args = [
            "-o",
            "junit_duration_report=call",
            "--durations=0",
        ],
        data = fixture.data + (["//agentplane/system_tests/k3s:recycling_data_disk"] if recycle else []) + guest_root_data,
        env = fixture.env | VM_DIAGNOSTICS_OFF | {
            "AGENTPLANE_K3S_REQUIRE_KVM": "1" if pool else "0",
            "AGENTPLANE_VM_SUPERVISION_CHECKS": "1",
        } | recycling_environment | guest_root_environment,
        exec_properties = properties,
        main = suite,
        tags = K3S_TAGS + tags,
        deps = [
            "//:conftest",
            "//agentplane/proto:session_pb2",
            "//agentplane/system_tests:conftest",
            "//agentplane/system_tests/driver:case_batch",
            "//agentplane/system_tests/driver:cluster",
            "//agentplane/system_tests/driver:native_platform",
            "//agentplane/system_tests/driver:native_environment",
            "//agentplane/system_tests/driver:environment",
            "//agentplane/system_tests/driver:scripted_upstream",
            "//agentplane/system_tests/deployment:stack",
            "//agentplane/system_tests/scenarios:vm_environment",
            "//agentplane/system_tests/vm:configuration",
            "//agentplane/system_tests/vm:pytest_plugin",
            "//agentplane/system_tests/vm:trace_contract",
            "//devinfra/testing:undeclared_outputs",
            "//util:net",
            "@pypi//protobuf",
            "@pypi//pytest",
            "@pypi//pytest_asyncio",
            "@pypi//pytest_bazel",
        ] + (["//agentplane/system_tests/k3s:recycling_probe"] if recycle else []) + extra_deps,
    )
