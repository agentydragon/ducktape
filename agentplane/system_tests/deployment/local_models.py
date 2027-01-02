"""The fixture renderer's selected routes for its scripted-model backend."""

# gazelle:include_dep @pypi//protobuf
from agentplane.proto import session_pb2
from model_catalog.catalog import ANTIGRAVITY_SONNET, GPT6_LUNA_RESPONSES, Route

LOCAL_MODEL_MODELS: dict[session_pb2.Harness, Route] = {
    session_pb2.HARNESS_CLAUDE: ANTIGRAVITY_SONNET,
    session_pb2.HARNESS_CODEX: GPT6_LUNA_RESPONSES,
}
