"""The deployed Firecracker backend preserves a live guest process through suspension."""

from __future__ import annotations

import asyncio
import base64
import json
import shlex
import ssl
import tempfile
import textwrap
from pathlib import Path
from uuid import uuid4

import grpc
from cryptography import x509
from cryptography.hazmat.primitives.serialization import Encoding
from tenacity import AsyncRetrying, retry_if_exception, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.environments.v1 import environment_service_pb2
from agentplane.grpc.calls import ServiceError
from agentplane.proto import session_pb2
from agentplane.system_tests.deployment.local_models import LOCAL_MODEL_MODELS
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.identity import sandbox_identity
from agentplane.system_tests.driver.native_platform import RUNNER_READY_SECONDS, NativePlatformClients
from agentplane.system_tests.driver.native_sandbox import wait_until_running
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, VM_WORKING_DIRECTORY, Sandboxes
from agentplane.system_tests.driver.scripted_turn import drive_scripted_turn
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.driver.session import Session
from agentplane.system_tests.driver.session_spec import environment_session_spec
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep @pypi//protobuf

_REPORT = "FIRECRACKER_PROOF "
_PROCESS_FILE = f"{VM_WORKING_DIRECTORY}/firecracker-process.json"
_CHILD = textwrap.dedent(
    """\
    import json, os, pathlib, time
    path = pathlib.Path(__import__('sys').argv[1])
    marker = os.urandom(24).hex()
    working_set = bytearray(64 * 1024 * 1024)
    working_set[::4096] = b'X' * (len(working_set) // 4096)
    (cgroup,) = [line.removeprefix('0::') for line in pathlib.Path('/proc/self/cgroup').read_text().splitlines()
                 if line.startswith('0::')]
    counter = 0
    while True:
        counter += 1
        evidence = dict(pid=os.getpid(), marker=marker, counter=counter, cgroup=cgroup,
                        start_ticks=pathlib.Path('/proc/self/stat').read_text().split()[21],
                        wall_ns=time.time_ns(), working_set_bytes=len(working_set))
        pending = path.with_suffix('.pending')
        pending.write_text(json.dumps(evidence))
        pending.replace(path)
        time.sleep(0.2)
    """
)


def _probe(*, start: bool, session_id: str, environment: tuple[str, str, str]) -> str:
    script = textwrap.dedent(
        f"""\
        import contextlib, json, os, pathlib, subprocess, sys, tempfile, time
        home = pathlib.Path.home()
        assert home == pathlib.Path('/state/home')
        assert home.stat().st_uid == os.getuid()
        assert home.stat().st_mode & 0o777 == 0o700
        (home / 'firecracker-home-proof').touch()
        path = pathlib.Path({_PROCESS_FILE!r})
        with contextlib.ExitStack() as stack:
            child = None
            if {start!r}:
                child_stderr = stack.enter_context(tempfile.TemporaryFile())
                child = subprocess.Popen([sys.executable, '-c', {_CHILD!r}, str(path)],
                                         stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                         stderr=child_stderr, start_new_session=True)
            deadline = time.monotonic() + 10
            while not path.exists():
                if time.monotonic() >= deadline:
                    message = 'live child did not start'
                    if child is not None:
                        status = child.poll()
                        state = 'still running' if status is None else f'exit status {{status}}'
                        fd = child_stderr.fileno()
                        size = os.fstat(fd).st_size
                        stderr_tail = os.pread(fd, 4096, max(0, size - 4096)).decode(errors='replace')
                        message += f'; child PID {{child.pid}} {{state}}; stderr tail: {{stderr_tail!r}}'
                    raise AssertionError(message)
                time.sleep(0.05)
        first = json.loads(path.read_text())
        while True:
            evidence = json.loads(path.read_text())
            os.kill(evidence['pid'], 0)
            assert pathlib.Path(f"/proc/{{evidence['pid']}}/stat").read_text().split()[21] == evidence['start_ticks']
            if evidence['counter'] > first['counter']:
                break
            assert time.monotonic() < deadline, 'live child made no progress'
            time.sleep(0.05)
        evidence['boot_id'] = pathlib.Path('/proc/sys/kernel/random/boot_id').read_text().strip()
        evidence['pid1'] = pathlib.Path('/proc/1/comm').read_text().strip()
        evidence['projected_sa_token_present'] = pathlib.Path('/var/run/secrets/kubernetes.io/serviceaccount/token').exists()
        rules = json.loads(subprocess.check_output(['agentplane', '--json', 'egress', 'rules'], text=True))
        evidence['egress_rules_identity'] = rules['identity']
        sessions = json.loads(subprocess.check_output(
            ['agentplane', '--json', 'session-dispatcher', 'list'], text=True))
        assert {session_id!r} in [session['sessionId'] for session in sessions['sessions']], sessions
        target = json.loads(subprocess.check_output(
            ['agentplane', '--json', 'environments', 'get', *{environment!r}], text=True))['target']
        assert (target['namespace'], target['name'], target['uid']) == {environment!r}, target
        evidence['mounts'] = {{line.split()[4]: line.split(' - ')[1].split()[0]
                              for line in pathlib.Path('/proc/self/mountinfo').read_text().splitlines()}}
        print({_REPORT!r} + json.dumps(evidence))
        """
    )
    return f"python3 -c {shlex.quote(script)}"


async def _renew_credentials(cluster: Cluster, secret_name: str) -> tuple[str, str]:
    original = json.loads(await cluster.kubectl("get", "secret", secret_name, "-o", "json"))
    # cert-manager remains the issuer. Deleting this disposable test Secret
    # exercises real reissuance, kubelet projection and live Workload API updates.
    await cluster.kubectl("delete", "secret", secret_name)
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(90), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            encoded = await cluster.kubectl("get", "secret", secret_name, "--ignore-not-found", "-o", "json")
            assert encoded, "cert-manager has not recreated the Secret"
            replacement = json.loads(encoded)
            assert replacement["metadata"]["uid"] != original["metadata"]["uid"]
            assert replacement["data"]["tls.crt"] != original["data"]["tls.crt"]
    return replacement["data"]["tls.crt"], replacement["data"]["ca.crt"]


async def _wait_for_served_certificate(cluster: Cluster, pod_name: str, credential: tuple[str, str]) -> None:
    proxy = json.loads(
        await cluster.kubectl("get", "secret", "environments-runtime-proxy-client-workload-tls", "-o", "json")
    )["data"]
    cert_pem, ca_pem = credential
    expected = x509.load_pem_x509_certificate(base64.b64decode(cert_pem))
    pod = json.loads(await cluster.kubectl("get", "pod", pod_name, "-o", "json"))
    # Firecracker forwards inbound Pod-IP traffic to the guest. Kubernetes
    # port-forward connects to loopback inside the Pod and bypasses that DNAT.
    address = pod["status"]["podIP"]
    with tempfile.TemporaryDirectory() as directory:
        cert, key = Path(directory) / "cert.pem", Path(directory) / "key.pem"
        cert.write_bytes(base64.b64decode(proxy["tls.crt"]))
        key.write_bytes(base64.b64decode(proxy["tls.key"]))
        trust = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        # URI-SAN identity is checked against the exact expected certificate
        # below; chain verification remains enabled.
        trust.check_hostname = False
        trust.load_verify_locations(cadata=base64.b64decode(ca_pem).decode())
        trust.load_cert_chain(cert, key)
        trust.set_alpn_protocols(["h2"])
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(90),
            wait=wait_fixed(1),
            retry=retry_if_exception_type((AssertionError, OSError)),
            reraise=True,
        ):
            with attempt:
                _, writer = await asyncio.wait_for(
                    asyncio.open_connection(address, 9090, ssl=trust, server_hostname="", ssl_handshake_timeout=5),
                    timeout=6,
                )
                actual = writer.get_extra_info("ssl_object").getpeercert(binary_form=True)
                # This probe ends at the authenticated TLS handshake. Abort instead
                # of racing TLS shutdown against the server's HTTP/2 SETTINGS frame.
                writer.transport.abort()
                await writer.wait_closed()
                assert actual == expected.public_bytes(Encoding.DER), "Runtime still serves its old certificate"


async def preserves_live_guest(
    cluster: Cluster, platform: NativePlatformClients, sandbox: Sandboxes, scripted: ScriptedUpstream
) -> None:
    view = await sandbox(f"systest-firecracker-{uuid4().hex[:8]}", template="environment-firecracker")
    pod = view.kubernetes_diagnostics.pod
    assert pod.uid
    harness = session_pb2.HARNESS_CODEX
    environment = platform.environment
    model = scripted.model(pod.name, harness)
    identity = await sandbox_identity(cluster, view)
    session = await Session.create(
        platform.dispatcher,
        platform.history,
        session_id=uuid4(),
        identity=identity,
        spec=environment_session_spec(
            view.target.name,
            view.target.uid,
            harness=harness,
            model=LOCAL_MODEL_MODELS[harness].id,
            cwd=VM_WORKING_DIRECTORY,
        ),
    )
    output = undeclared_outputs_dir() / "firecracker"
    output.mkdir(exist_ok=True)

    async def probe(number: int) -> dict[str, object]:
        turn, _ = await drive_scripted_turn(
            session,
            command_id=f"firecracker-{number}",
            prompt="Run the guest proof command.",
            model=model,
            shell_command=_probe(
                start=number == 1,
                session_id=str(session.session_id),
                environment=(view.target.namespace, view.target.name, view.target.uid),
            ),
            shell_call_id=f"guest-proof-{number}",
            response="Guest proof observed.",
        )
        await session.assert_completed_summary()
        (output / f"turn-{number}.txt").write_text(turn.transcript)
        reports = [
            line.removeprefix(_REPORT)
            for block in turn.tool_outputs
            for line in block.splitlines()
            if line.startswith(_REPORT)
        ]
        assert len(reports) == 1, turn.transcript
        report = json.loads(reports[0])
        assert isinstance(report, dict), report
        assert report["egress_rules_identity"] == {"name": identity.name, "uid": identity.uid}, report
        return report

    pod_json = json.loads(await cluster.kubectl("get", "pod", pod.name, "-o", "json"))
    (launcher,) = [
        container for container in pod_json["spec"]["containers"] if container["name"] == ENVIRONMENT_RUNTIME_CONTAINER
    ]
    memory_limit = int(launcher["resources"]["limits"]["memory"])
    assert pod_json["status"]["qosClass"] == "Burstable"

    async def wait_for_checkpoint(cycle: int) -> dict[str, object]:
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(300), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
        ):
            with attempt:
                # Use the launcher's cgroup, which includes the VMM and buffered snapshot writes.
                # The kernel high-water mark captures spikes between samples.
                raw_memory = await cluster.exec(
                    pod.name,
                    "sh",
                    "-ec",
                    'cg="/sys/fs/cgroup$(cut -d: -f3 /proc/self/cgroup)"; '
                    'cat "$cg/memory.current" "$cg/memory.peak" "$cg/memory.max" "$cg/memory.stat" "$cg/memory.events"',
                    container=ENVIRONMENT_RUNTIME_CONTAINER,
                    timeout_s=10,
                )
                current, peak, maximum, *counters = raw_memory.splitlines()
                sample = {
                    "cycle": cycle,
                    "current_bytes": int(current),
                    "peak_bytes": int(peak),
                    "limit_bytes": int(maximum),
                    **{name: int(value) for name, value in (line.split() for line in counters)},
                }
                with (output / "launcher-memory.jsonl").open("a") as samples:
                    samples.write(json.dumps(sample) + "\n")
                assert sample["limit_bytes"] == memory_limit, sample
                assert sample["oom_kill"] == 0, sample
                suspended = await environment.get_environment(view.target)
                assert suspended.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_SUSPENDED
                assert suspended.observed_state.stop_stage == "Stopped", suspended.observed_state
                assert suspended.kubernetes_diagnostics.pod.uid == pod.uid
        # The launcher reports suspended only after committing the checkpoint and reaping the VMM.
        status = json.loads(
            await cluster.kubectl(
                "get", "--raw", f"/api/v1/namespaces/{cluster.namespace}/pods/{pod.name}:9092/proxy/state"
            )
        )
        assert isinstance(status, dict), status
        assert status["phase"] == "suspended", status
        return status

    before = await probe(1)
    assert before["pid1"] == "systemd"
    assert before["working_set_bytes"] == 64 * 1024 * 1024
    assert str(before["cgroup"]).startswith("/agentplane.slice/agentplane-commands.slice/"), before
    assert before["projected_sa_token_present"] is False
    mounts = before["mounts"]
    assert isinstance(mounts, dict)
    for mount, filesystem in {
        "/": "ext4",
        "/run/agentplane/environment": "erofs",
        "/state": "ext4",
        "/state/workspaces": "ext4",
        "/run/agentplane/config": "iso9660",
        "/run/agentplane/sandbox": "iso9660",
        "/run/agentplane/trust": "iso9660",
    }.items():
        assert mounts[mount] == filesystem, before
    credential_id = pod_json["metadata"]["labels"]["agentplane.allegedly.works/environment-runtime-credential"]
    record = json.loads(await cluster.kubectl("get", "workloadcredential", view.target.name, "-o", "json"))
    assert record["status"]["credentialID"] == credential_id, record["status"]
    secret_name = record["status"]["secretName"]
    running_credential = await _renew_credentials(cluster, secret_name)
    await _wait_for_served_certificate(cluster, pod.name, running_credential)

    async def runtime_diagnostics() -> session_pb2.EnvironmentRuntimeStatus:
        response: environment_service_pb2.GetRuntimeDiagnosticsResponse = await environment.unary(
            environment.stub.GetRuntimeDiagnostics,
            environment_service_pb2.GetRuntimeDiagnosticsRequest(target=view.target),
        )
        assert response.target == view.target
        assert response.incarnation_uid == pod.uid
        return response.status

    initial = await runtime_diagnostics()
    (process,) = [row for row in initial.processes if str(session.session_id) in row.assigned_session_ids]
    assert process.process_id
    assert initial.environment_runtime_boot_id
    # Exercise the conditional idle admission barrier as well as the VM primitive.
    # The live background child remains eligible for RAM-preserving autosuspend.
    await cluster.kubectl(
        "patch", "sandbox", view.target.name, "--type=merge", "-p", json.dumps({"spec": {"idleSuspendAfter": "1m"}})
    )
    status = await wait_for_checkpoint(1)
    stopped = json.loads(await cluster.kubectl("get", "sandbox", view.target.name, "-o", "json"))
    assert stopped["status"]["suspendedBy"] == "Idle", stopped["status"]
    assert stopped["status"]["firecrackerSuspension"]["phase"] == "Checkpointing", stopped["status"]
    pod_json = json.loads(await cluster.kubectl("get", "pod", pod.name, "-o", "json"))
    assert pod_json["metadata"]["uid"] == pod.uid
    assert all(row.get("restartCount", 0) == 0 for row in pod_json["status"]["containerStatuses"])
    thaw_credential = await _renew_credentials(cluster, secret_name)
    await cluster.kubectl(
        "patch", "sandbox", view.target.name, "--type=merge", "-p", json.dumps({"spec": {"idleSuspendAfter": None}})
    )
    await environment.resume_environment(view.target)
    resumed = await wait_until_running(environment, view.target)
    await _wait_for_served_certificate(cluster, pod.name, thaw_credential)
    assert resumed.kubernetes_diagnostics.pod.uid == pod.uid
    resumed_sandbox = json.loads(await cluster.kubectl("get", "sandbox", view.target.name, "-o", "json"))
    assert resumed_sandbox["status"]["firecrackerSuspension"]["phase"] == "Released", resumed_sandbox["status"]
    restored: session_pb2.EnvironmentRuntimeStatus = await AsyncRetrying(
        stop=stop_after_delay(RUNNER_READY_SECONDS),
        wait=wait_fixed(2),
        retry=retry_if_exception(lambda err: isinstance(err, ServiceError) and err.code == grpc.StatusCode.UNAVAILABLE),
        reraise=True,
    )(runtime_diagnostics)
    assert restored.environment_runtime_boot_id == initial.environment_runtime_boot_id
    (continued_process,) = [row for row in restored.processes if str(session.session_id) in row.assigned_session_ids]
    assert continued_process.process_id == process.process_id
    after = await probe(2)
    for key in ("boot_id", "pid", "start_ticks", "marker", "cgroup"):
        assert after[key] == before[key], (before, after)
    assert int(str(after["counter"])) > int(str(before["counter"]))

    # Exercise full capture from a restored, actively used memory mapping. A
    # cold capture alone never observes the overlapping restore and dump buffers.
    await environment.suspend_environment(view.target)
    await wait_for_checkpoint(2)
    await environment.resume_environment(view.target)
    resumed_again = await wait_until_running(environment, view.target)
    assert resumed_again.kubernetes_diagnostics.pod.uid == pod.uid
    after_second = await probe(3)
    for key in ("boot_id", "pid", "start_ticks", "marker", "cgroup", "working_set_bytes"):
        assert after_second[key] == before[key], (before, after_second)
    assert int(str(after_second["counter"])) > int(str(after["counter"]))
    (output / "continuation.json").write_text(
        json.dumps(
            {
                "sandbox_uid": view.target.uid,
                "pod_uid": pod.uid,
                "runtime_boot_id": initial.environment_runtime_boot_id,
                "suspended_launcher": status,
                "process_id": process.process_id,
                "before": before,
                "after": after,
                "after_second": after_second,
            },
            indent=2,
        )
        + "\n"
    )
