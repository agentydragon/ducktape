"""cert-manager for workload registrations.

The Policy Controller issues each registration a credential ID and requests its Certificate from the API server;
cert-manager is played here, issuing every Certificate from a throwaway CA.
"""

from __future__ import annotations

import asyncio
import datetime
import tempfile
from pathlib import Path
from typing import Any, cast

from kubernetes_asyncio import client as k8s_client

from agentplane.testing.kubernetes import CustomObjectsClient
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf

_CERT_MANAGER = ("cert-manager.io", "v1")
_CERTIFICATES_PLURAL = "certificates"
_MERGE_PATCH = "application/merge-patch+json"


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
