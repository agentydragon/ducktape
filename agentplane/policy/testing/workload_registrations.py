"""Workload registrations requested through PolicyService as the Sandbox Controller and the Crossplane provider
request them.

The Policy Controller issues each registration a credential ID and requests its Certificate from the API server;
cert-manager is played here, issuing every Certificate from a throwaway CA.
"""

from __future__ import annotations

import asyncio
import datetime
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Any, cast

from kubernetes_asyncio import client as k8s_client

from agentplane.net.peertls.config import CROSSPLANE_PROVIDER_AGENTPLANE_URI, SANDBOX_CONTROLLER_URI
from agentplane.policy.testing.policy_controller_process import PolicyController
from agentplane.policy.v1 import policy_service_pb2
from agentplane.testing.kubernetes import CustomObjectsClient
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.retry import assertion_attempts
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf, make_ca

# gazelle:include_dep @pypi//protobuf

_CERT_MANAGER = ("cert-manager.io", "v1")
_CERTIFICATES_PLURAL = "certificates"
_MERGE_PATCH = "application/merge-patch+json"
# A fixture Policy Controller may not hold its issuer lease until its Kubernetes API is responsive.
_ISSUANCE_TIMEOUT_SECONDS = 45


@dataclass(frozen=True)
class Registration:
    record_uid: str
    credential_id: str
    uri: str


async def request_registration(
    controller: PolicyController,
    api: KubernetesApiServer,
    request: policy_service_pb2.EnsureWorkloadRegistrationRequest,
) -> Registration:
    """Request `request` as the Sandbox Controller until the controller issues it, accepting its binding if any."""
    ca = make_ca("cert-manager test issuer")
    async with controller.client(SANDBOX_CONTROLLER_URI) as policy, asyncio.timeout(_ISSUANCE_TIMEOUT_SECONDS):
        credential: tuple[str, str] | None = None
        async for attempt in assertion_attempts(timeout=_ISSUANCE_TIMEOUT_SECONDS, interval=0.05, reraise=True):
            with attempt:
                response = await policy.ensure_workload_registration(request)
                if response.HasField("issued") and (response.issued.accepted or not request.HasField("binding")):
                    credential = (response.issued.credential_id, response.issued.uri)
                    break
                await issue_certificates(api, ca, request.owner.namespace)
                raise AssertionError("workload registration is not issued yet")
        assert credential is not None
        inspected = await policy.inspect_workload_registration(request.owner)
        assert inspected is not None
        return Registration(record_uid=inspected.record_uid, credential_id=credential[0], uri=credential[1])


async def request_standing_registration(
    controller: PolicyController,
    api: KubernetesApiServer,
    owner: policy_service_pb2.StandingWorkloadRegistration,
    *,
    identity_name: str,
) -> Registration:
    """Declare `owner` for `identity_name` as the Crossplane provider until the controller issues it."""
    ca = make_ca("cert-manager test issuer")
    async with (
        controller.client(CROSSPLANE_PROVIDER_AGENTPLANE_URI) as policy,
        asyncio.timeout(_ISSUANCE_TIMEOUT_SECONDS),
    ):
        identity = await policy.get_identity(identity_name)
        if identity is None:
            raise LookupError(f"standing registration Identity {identity_name!r} does not exist")
        registration_uid: str | None = None
        async for attempt in assertion_attempts(timeout=_ISSUANCE_TIMEOUT_SECONDS, interval=0.05, reraise=True):
            with attempt:
                registration = await policy.ensure_standing_registration(
                    owner, identity_name=identity_name, identity_uid=identity.identity.uid
                )
                ready = (await policy.get_standing_registration(owner)).ready
                if not ready:
                    await issue_certificates(api, ca, owner.namespace)
                assert ready, owner
                registration_uid = registration.uid
                break
        assert registration_uid is not None
    # A standing registration's Secret, which its workloads mount, keeps its name across credential IDs.
    certificate = await cast(CustomObjectsClient, k8s_client.CustomObjectsApi(api.api)).get_namespaced_custom_object(
        *_CERT_MANAGER, owner.namespace, _CERTIFICATES_PLURAL, f"svid-{owner.name}"
    )
    uri = certificate["spec"]["uris"][0]
    return Registration(record_uid=registration_uid, credential_id=uri.rsplit("/", 1)[1], uri=uri)


async def revoke_registration(
    controller: PolicyController, owner: policy_service_pb2.WorkloadRegistrationOwner
) -> None:
    """Revoke `owner`'s current registration as the Sandbox Controller does once its Sandbox is gone."""
    async with controller.client(SANDBOX_CONTROLLER_URI) as policy:
        current = await policy.inspect_workload_registration(owner)
        assert current is not None
        await policy.revoke_workload_registration(owner, record_uid=current.record_uid)


async def issue_certificates(api: KubernetesApiServer, ca: CertificateAuthority, namespace: str) -> None:
    """Do what cert-manager does for every Certificate in `namespace` not yet Ready: a key pair for its URI from `ca`
    in its Secret, labelled from its secretTemplate, then the Certificate Ready."""
    custom = cast(CustomObjectsClient, k8s_client.CustomObjectsApi(api.api))
    core = k8s_client.CoreV1Api(api.api)
    certificates = await custom.list_namespaced_custom_object(*_CERT_MANAGER, namespace, _CERTIFICATES_PLURAL)
    for certificate in certificates["items"]:
        metadata, spec = certificate["metadata"], certificate["spec"]
        if certificate.get("status", {}).get("conditions") or metadata.get("deletionTimestamp"):
            continue
        secret = k8s_client.V1Secret(
            metadata=k8s_client.V1ObjectMeta(
                name=spec["secretName"],
                labels=spec.get("secretTemplate", {}).get("labels"),
                annotations={"cert-manager.io/certificate-name": metadata["name"]},
            ),
            type="kubernetes.io/tls",
            string_data=await asyncio.to_thread(_key_pair, ca, spec["uris"][0]),
        )
        try:
            await core.create_namespaced_secret(namespace, secret)
        except k8s_client.ApiException as error:
            if error.status != 409:
                raise
            await core.replace_namespaced_secret(spec["secretName"], namespace, secret)
        ready: dict[str, Any] = {
            "type": "Ready",
            "status": "True",
            "reason": "Ready",
            "message": "test issued",
            "lastTransitionTime": datetime.datetime.now(datetime.UTC).strftime("%Y-%m-%dT%H:%M:%SZ"),
        }
        # Pod replacement can retire a Certificate while we issue its Secret.
        # Only mark the version we issued for; the next pass sees any successor.
        try:
            await custom.patch_namespaced_custom_object_status(
                *_CERT_MANAGER,
                namespace,
                _CERTIFICATES_PLURAL,
                metadata["name"],
                {"metadata": {"resourceVersion": metadata["resourceVersion"]}, "status": {"conditions": [ready]}},
                _content_type=_MERGE_PATCH,
            )
        except k8s_client.ApiException as error:
            if error.status not in (404, 409):
                raise


def _key_pair(ca: CertificateAuthority, uri: str) -> dict[str, str]:
    with tempfile.TemporaryDirectory() as directory:
        cert_file, key_file = issue_workload_leaf(ca, uri, Path(directory))
        return {"tls.crt": cert_file.read_text(), "tls.key": key_file.read_text()}
