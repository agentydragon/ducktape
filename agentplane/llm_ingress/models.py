"""The default attribution for the LLM ingress settings (`config.proto`)."""

from agentplane.llm_ingress import config_pb2


def default_attribution() -> config_pb2.Attribution:
    return config_pb2.Attribution(
        json_headers=[
            config_pb2.JsonHeader(
                name="x-litellm-spend-logs-metadata",
                fields=[
                    config_pb2.Field(key="agentplane.namespace", claim=config_pb2.VERIFIED_CLAIM_NAMESPACE),
                    config_pb2.Field(key="agentplane.service_account", claim=config_pb2.VERIFIED_CLAIM_SERVICE_ACCOUNT),
                    config_pb2.Field(key="agentplane.pod_name", claim=config_pb2.VERIFIED_CLAIM_POD_NAME),
                    config_pb2.Field(key="agentplane.pod_uid", claim=config_pb2.VERIFIED_CLAIM_POD_UID),
                    config_pb2.Field(key="agentplane.identity", claim=config_pb2.VERIFIED_CLAIM_IDENTITY),
                    config_pb2.Field(key="agentplane.identity_uid", claim=config_pb2.VERIFIED_CLAIM_IDENTITY_UID),
                    config_pb2.Field(key="agentplane.environment_uid", claim=config_pb2.VERIFIED_CLAIM_ENVIRONMENT_UID),
                    config_pb2.Field(key="agentplane.session_id", claim=config_pb2.VERIFIED_CLAIM_SESSION_ID),
                ],
            )
        ]
    )
