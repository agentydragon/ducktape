"""Verified caller claims and the default attribution for the LLM ingress settings (`config.proto`)."""

from enum import StrEnum

from agentplane.llm_ingress import config_pb2


class VerifiedClaim(StrEnum):
    """Fields supplied by the authenticated caller.

    A ServiceAccount caller has no identity claims and an Identity caller no namespace or
    service_account claim; only a delegated central-sampler call has a session_id. A field whose
    claim the caller lacks is omitted. The `step_id`, `attempt_id` and `attempt_no` claims of a
    sampler's provider call have no source string; write them as `Field.claim`.
    """

    NAMESPACE = "namespace"
    SERVICE_ACCOUNT = "service_account"
    POD_NAME = "pod_name"
    POD_UID = "pod_uid"
    IDENTITY = "identity"
    IDENTITY_UID = "identity_uid"
    SESSION_ID = "session_id"


def default_attribution() -> config_pb2.Attribution:
    return config_pb2.Attribution(
        json_headers=[
            config_pb2.JsonHeader(
                name="x-litellm-spend-logs-metadata",
                fields=[
                    config_pb2.Field(key="agentplane.namespace", source=VerifiedClaim.NAMESPACE),
                    config_pb2.Field(key="agentplane.service_account", source=VerifiedClaim.SERVICE_ACCOUNT),
                    config_pb2.Field(key="agentplane.pod_name", source=VerifiedClaim.POD_NAME),
                    config_pb2.Field(key="agentplane.pod_uid", source=VerifiedClaim.POD_UID),
                    config_pb2.Field(key="agentplane.identity", source=VerifiedClaim.IDENTITY),
                    config_pb2.Field(key="agentplane.identity_uid", source=VerifiedClaim.IDENTITY_UID),
                    config_pb2.Field(key="agentplane.session_id", source=VerifiedClaim.SESSION_ID),
                ],
            )
        ]
    )
