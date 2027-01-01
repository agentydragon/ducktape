"""Exercise the built Identity reconciler and PostgreSQL-backed PolicyService in disposable k3s."""

from __future__ import annotations

import os
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path

import grpc
import pytest
import pytest_bazel
from cdk8s import App, Chart
from google.protobuf import duration_pb2, json_format
from python.runfiles import Runfiles

from agentplane.grpc.calls import dial
from agentplane.identity.auth import listener_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import (
    APP_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    POLICY_CONTROLLER_URI,
    SESSIONS_URI,
)
from agentplane.policy import config_pb2
from agentplane.policy.api import policy_service_pb2 as pb, policy_service_pb2_grpc as rpc
from agentplane.policy.service_callers import service_caller_methods
from agentplane.policy.testing.policy_client import PolicyClient
from agentplane.system_tests.deployment.fixture_database import add_database
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.port_forward import PortForward, async_port_forward
from agentplane.system_tests.k3s import baseline
from agentplane.system_tests.k3s.image_manifest import ImageManifest
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf, make_ca
from cluster.cdk8s.agentplane.service_database import Database

# Aliased: the Policy Controller's `config_pb2` is imported above.
from cluster.providers.agentplane.internal.policyservice import config_pb2 as provider_config_pb2
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//types_grpcio
# gazelle:include_dep @pypi//types_protobuf

_NAMESPACE = "identity-acceptance"
_POLICY_DNS = f"policy-controller.{_NAMESPACE}.svc.cluster.local"
_POLICY_PORT = 8083
_TLS_DIR = Path("/etc/fixture-tls")
_IDENTITY_NAME = "declared-identity"
_IDENTITY_RESOURCE = "identities.agentplane.m.allegedly.works"
_DESCRIPTION = "Identity reconciled by the Crossplane acceptance test"
_CLAIM_KEY = "acceptance-session"
_RPC_TIMEOUT = 10.0


def _issue(ca: CertificateAuthority, uri: str, directory: Path) -> tuple[Path, Path]:
    directory.mkdir()
    return issue_workload_leaf(ca, uri, directory, dns_name=_POLICY_DNS)


async def _install(cluster: Cluster, root: Path, directory: Path, ca: CertificateAuthority) -> None:
    await cluster.kubectl("create", "namespace", _NAMESPACE)
    crds = root / os.environ["IDENTITY_PROVIDER_CRDS_RLOCATION"]
    await cluster.kubectl("apply", "--server-side", "-f", str(crds))
    await cluster.kubectl("wait", "--for=condition=Established", "-f", str(crds), "--timeout=30s")

    chart = Chart(App(), "identity-provider-postgres")
    add_database(chart, namespace=_NAMESPACE, databases=[Database.POLICY])
    for obj in chart.to_json():
        await cluster.kubectl("apply", "-f", "-", body=obj)
    await cluster.wait_for_rollout("deployment/postgres")

    ca_file = directory / "ca.pem"
    ca_file.write_bytes(ca.cert_pem)
    policy = config_pb2.Settings(
        policy_namespace=_NAMESPACE,
        rpc=listener_pb2.Listener(
            listen_address=f":{_POLICY_PORT}",
            tls=listener_pb2.TLS(cert_file=str(_TLS_DIR / "cert.pem"), key_file=str(_TLS_DIR / "key.pem")),
            spiffe=listener_pb2.SpiffeAuth(ca_file=str(_TLS_DIR / "ca.pem")),
        ),
        service_caller_methods=service_caller_methods(
            readers=[APP_URI, CROSSPLANE_PROVIDER_AGENTPLANE_URI],
            writers=[APP_URI, CROSSPLANE_PROVIDER_AGENTPLANE_URI],
            managers=[],
        ),
        claim_owner_kinds={SESSIONS_URI: config_pb2.CLAIM_OWNER_KIND_SESSION},
        database_max_connections=4,
        binding_sweep_interval=duration_pb2.Duration(seconds=60),
        policy_expiry_interval=duration_pb2.Duration(seconds=60),
    )
    provider = provider_config_pb2.Settings(
        policy_service=peertls_config_pb2.PolicyServicePeer(
            target=f"{_POLICY_DNS}:{_POLICY_PORT}",
            tls=peertls_config_pb2.ClientTLS(
                client_uri=CROSSPLANE_PROVIDER_AGENTPLANE_URI,
                server_uri=POLICY_CONTROLLER_URI,
                ca_file=str(_TLS_DIR / "ca.pem"),
                cert_file=str(_TLS_DIR / "cert.pem"),
                key_file=str(_TLS_DIR / "key.pem"),
            ),
        )
    )
    for name, uri, settings in (
        (
            "policy-controller",
            POLICY_CONTROLLER_URI,
            json_format.MessageToJson(policy, preserving_proto_field_name=True),
        ),
        (
            "identity-provider",
            CROSSPLANE_PROVIDER_AGENTPLANE_URI,
            json_format.MessageToJson(provider, preserving_proto_field_name=True),
        ),
    ):
        cert, key = _issue(ca, uri, directory / name)
        config = cert.parent / "settings.yaml"
        config.write_text(settings)
        await cluster.kubectl("create", "configmap", f"{name}-settings", f"--from-file=settings.yaml={config}")
        await cluster.kubectl(
            "create",
            "secret",
            "generic",
            f"{name}-tls",
            f"--from-file=ca.pem={ca_file}",
            f"--from-file=cert.pem={cert}",
            f"--from-file=key.pem={key}",
        )

    await cluster.kubectl("apply", "-f", str(root / os.environ["IDENTITY_PROVIDER_FIXTURE_RLOCATION"]))
    await cluster.kubectl(
        "wait", "--for=condition=Ready", "pod/policy-controller", "pod/identity-provider", "--timeout=60s"
    )


def _client_credentials(ca: CertificateAuthority, uri: str, directory: Path) -> grpc.ChannelCredentials:
    cert, key = _issue(ca, uri, directory)
    return grpc.ssl_channel_credentials(
        root_certificates=ca.cert_pem, private_key=key.read_bytes(), certificate_chain=cert.read_bytes()
    )


@asynccontextmanager
async def _provider_fixture(
    root: Path, k3s_binary: Path, tmp_path: Path
) -> AsyncIterator[tuple[Cluster, grpc.aio.Channel, rpc.PolicyServiceAsyncStub]]:
    node = baseline.K3s(tmp_path, k3s_binary)
    cluster = Cluster(node.kubeconfig, _NAMESPACE, (str(k3s_binary), "kubectl"))
    baseline.stop_previous()
    process = node.start(layers_in_memory=False, preserve_image_store=False)
    try:
        node.import_images(ImageManifest(root).layouts("fixture"))
        ca = make_ca("Identity provider acceptance")
        await _install(cluster, root, tmp_path, ca)
        reader_credentials = _client_credentials(ca, APP_URI, tmp_path / "reader")
        claim_credentials = _client_credentials(ca, SESSIONS_URI, tmp_path / "claimant")
        forward = PortForward(
            cluster.command("port-forward"),
            resource="service/policy-controller",
            local_address="127.0.0.1",
            local_port=None,
            remote_port=_POLICY_PORT,
        )
        async with (
            async_port_forward(forward) as target,
            dial(target, channel_credentials=reader_credentials, server_name=_POLICY_DNS) as reader,
            dial(target, channel_credentials=claim_credentials, server_name=_POLICY_DNS) as claimant,
        ):
            yield cluster, reader, rpc.PolicyServiceStub(claimant)
    except BaseException:
        output = undeclared_outputs_dir()
        (output / "cluster-report.txt").write_text(node.report(_NAMESPACE))
        for workload in ("pod/identity-provider", "pod/policy-controller", "deployment/postgres"):
            logs = node.kubectl("-n", _NAMESPACE, "logs", workload, "--tail=100", check=False)
            (output / f"{workload.split('/')[1]}.log").write_text(logs)
        identity = node.kubectl("-n", _NAMESPACE, "get", _IDENTITY_RESOURCE, "-o", "yaml", check=False)
        (output / "identities.yaml").write_text(identity)
        raise
    finally:
        node.stop(process)


@pytest.mark.asyncio
async def test_identity_provider(runfiles: Runfiles, k3s_binary: Path, tmp_path: Path) -> None:
    async with _provider_fixture(runfiles.root(), k3s_binary, tmp_path) as (cluster, app_channel, claimant):
        reader = PolicyClient(app_channel, timeout_s=_RPC_TIMEOUT)
        app: rpc.PolicyServiceAsyncStub = rpc.PolicyServiceStub(app_channel)
        declaration = {
            "apiVersion": "agentplane.m.allegedly.works/v1alpha1",
            "kind": "Identity",
            "metadata": {"name": _IDENTITY_NAME},
            "spec": {"forProvider": {"description": _DESCRIPTION}},
        }
        resource = f"{_IDENTITY_RESOURCE}/{_IDENTITY_NAME}"
        assert await reader.get_identity(_IDENTITY_NAME) is None
        await cluster.kubectl("apply", "--server-side", "-f", "-", body=declaration)
        for condition in ("Ready", "Synced"):
            await cluster.kubectl("wait", f"--for=condition={condition}", resource, "--timeout=60s")
        record = await reader.get_identity(_IDENTITY_NAME)
        assert record is not None
        record_uid = record.identity.uid
        assert record.spec.description == _DESCRIPTION
        identity = await cluster.get_object(_IDENTITY_RESOURCE, _IDENTITY_NAME)
        object_uid = identity["metadata"]["uid"]
        assert record_uid
        assert identity["status"]["atProvider"]["uid"] == record_uid != object_uid

        await cluster.kubectl("apply", "--server-side", "-f", "-", body=declaration)
        reapplied = await cluster.get_object(_IDENTITY_RESOURCE, _IDENTITY_NAME)
        assert reapplied["metadata"]["uid"] == object_uid
        assert reapplied["status"]["atProvider"]["uid"] == record_uid
        assert await reader.get_identity(_IDENTITY_NAME) == record

        await claimant.RegisterIdentityClaim(
            pb.RegisterIdentityClaimRequest(
                identity_name=_IDENTITY_NAME, identity_uid=record_uid, claim_key=_CLAIM_KEY
            ),
            timeout=_RPC_TIMEOUT,
        )
        with pytest.raises(grpc.aio.AioRpcError) as refused:
            await app.DeleteIdentity(
                pb.DeleteIdentityRequest(namespace=record.identity.namespace, name=_IDENTITY_NAME, uid=record_uid),
                timeout=_RPC_TIMEOUT,
            )
        assert refused.value.code() == grpc.StatusCode.FAILED_PRECONDITION

        await cluster.kubectl("delete", resource, "--wait=false")
        await cluster.kubectl("wait", "--for=condition=Synced=False", resource, "--timeout=60s")
        deleting = await cluster.get_object(_IDENTITY_RESOURCE, _IDENTITY_NAME)
        assert deleting["metadata"]["deletionTimestamp"]
        assert "finalizer.managedresource.crossplane.io" in deleting["metadata"]["finalizers"]
        assert deleting["status"]["atProvider"]["uid"] == record_uid
        synced = next(condition for condition in deleting["status"]["conditions"] if condition["type"] == "Synced")
        assert synced["reason"] == "ReconcileError", synced
        assert await reader.get_identity(_IDENTITY_NAME) == record

        await claimant.ReleaseIdentityClaim(
            pb.ReleaseIdentityClaimRequest(identity_uid=record_uid, claim_key=_CLAIM_KEY), timeout=_RPC_TIMEOUT
        )
        await cluster.kubectl("wait", "--for=delete", resource, "--timeout=60s")
        assert await reader.get_identity(_IDENTITY_NAME) is None


if __name__ == "__main__":
    pytest_bazel.main()
