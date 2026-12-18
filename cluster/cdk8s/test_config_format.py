"""Config text preserves mapping keys and serializes complete nested typed values."""

import json
from pathlib import Path
from typing import Any

import protovalidate
import pytest
import pytest_bazel
import yaml
from google.protobuf.message import Message
from pydantic import (
    AnyHttpUrl,
    BaseModel,
    ConfigDict,
    Field,
    SerializerFunctionWrapHandler,
    field_serializer,
    model_serializer,
)

from agentplane.action_service import config_pb2 as action_config_pb2
from agentplane.action_service.api.contracts import executor_kind_pb2
from agentplane.net.peertls import config_pb2
from cluster.cdk8s import config_format_fixture_pb2
from cluster.cdk8s.config_format import compact_json_config, json_config, yaml_config
from cluster.rotators.attic_jwt_rotation.config import (
    Config,
    KubernetesDestination,
    KubernetesSecretDestination,
    SopsDestination,
    Token,
    WorkspaceNotification,
)
from util.settings_contract import validate_settings_fragment


class Peer(BaseModel):
    url: AnyHttpUrl
    token_file: Path
    retries: int = 3
    optional: str | None = None
    account: str = Field(default="app", serialization_alias="accountName")

    @field_serializer("token_file")
    def serialize_token_file(self, value: Path) -> str:
        return f"file:{value.as_posix()}"

    @model_serializer(mode="wrap", when_used="json")
    def serialize_entry(self, handler: SerializerFunctionWrapHandler) -> dict[str, Any]:
        serialized: dict[str, Any] = handler(self)
        serialized["serialized"] = True
        return serialized


class Settings(BaseModel):
    peer: Peer
    peers: list[Peer]
    named_peers: dict[str, Peer]
    database_url: str


class AliasedPeer(BaseModel):
    model_config = ConfigDict(serialize_by_alias=True)
    account: str = Field(serialization_alias="accountName")


class ExtendedPeer(Peer):
    additional: str


class FloatSettings(BaseModel):
    model_config = ConfigDict(ser_json_inf_nan="strings")
    value: float


def _render(format: str, data: BaseModel | Message | dict[str, Any]) -> dict[str, Any]:
    decoded = yaml.safe_load(yaml_config(data)) if format == "yaml" else json.loads(json_config(data))
    assert isinstance(decoded, dict)
    return decoded


@pytest.mark.parametrize("nested", [False, True])
def test_json_preserves_model_number_encoding(nested: bool) -> None:
    settings = FloatSettings(value=float("inf"))
    rendered = json_config({"settings": settings} if nested else settings)
    expected = {"value": "Infinity"}
    assert json.loads(rendered) == ({"settings": expected} if nested else expected)


@pytest.mark.parametrize("format", ["yaml", "json"])
def test_complete_and_nested_models_use_their_serializers(format: str) -> None:
    peer = Peer(url=AnyHttpUrl("http://peer.invalid"), token_file=Path("/tokens/peer"), optional=None, account="app")
    content: dict[str, Any] = {"peer": peer, "peers": [peer], "named_peers": {"worker": peer}}
    fragment = validate_settings_fragment(Settings, content)
    expected: dict[str, Any] = {
        "url": "http://peer.invalid/",
        "token_file": "file:/tokens/peer",
        "account": "app",
        "retries": 3,
        "serialized": True,
    }
    if format == "json":
        expected["optional"] = None
    assert _render(format, peer) == expected
    assert _render(format, fragment) == {"peer": expected, "peers": [expected], "named_peers": {"worker": expected}}
    assert fragment is content
    assert content["peer"] is peer
    assert content["peers"][0] is peer
    assert peer.model_fields_set == {"url", "token_file", "optional", "account"}


@pytest.mark.parametrize("format", ["yaml", "json"])
def test_models_control_their_serialization_aliases(format: str) -> None:
    content = {"peer": AliasedPeer(account="app")}
    rendered = _render(format, content)
    assert rendered == {"peer": {"accountName": "app"}}


@pytest.mark.parametrize("format", ["yaml", "json"])
def test_serialization_retains_nested_field_schema(format: str) -> None:
    entry = ExtendedPeer(
        url=AnyHttpUrl("http://peer.invalid"), token_file=Path("/tokens/peer"), additional="subclass-only"
    )
    settings = Settings(peer=entry, peers=[entry], named_peers={"worker": entry}, database_url="test-db")
    rendered = _render(format, settings)
    # A field typed as Peer serializes only the base schema, including inside a list or map.
    expected = _render(format, entry)
    assert expected["additional"] == "subclass-only"
    del expected["additional"]
    assert rendered == {
        "peer": expected,
        "peers": [expected],
        "named_peers": {"worker": expected},
        "database_url": "test-db",
    }


def test_yaml_keeps_cdk8s_null_omission() -> None:
    peer = Peer(url=AnyHttpUrl("http://peer.invalid"), token_file=Path("/tokens/peer"), optional=None)
    result = yaml.safe_load(yaml_config({"peer": peer, "optional": None}, exclude_none=True))
    assert set(result) == {"peer"}
    assert result["peer"] == _render("yaml", peer)
    assert "optional" not in result["peer"]


@pytest.mark.parametrize("format", ["yaml", "json"])
@pytest.mark.parametrize("nested", [False, True])
def test_config_preserves_default_destination_discriminators(format: str, nested: bool) -> None:
    config = Config(
        tokens=[
            Token(
                name="reader",
                sub="reader",
                validity="1 year",
                pull=["main"],
                destination=SopsDestination(sops_file=Path("reader.sops.yaml")),
            ),
            Token(
                name="writer",
                sub="writer",
                validity="1 year",
                pull=["main"],
                destination=KubernetesDestination(
                    secret=KubernetesSecretDestination(namespace="nix-cache", name="attic-token", key="token"),
                    notification=WorkspaceNotification(
                        workspace="github-secrets-sync", annotation_key="test/token-version"
                    ),
                ),
            ),
        ]
    )

    content = {"settings": config} if nested else config
    rendered = _render(format, content)
    settings = rendered["settings"] if nested else rendered

    assert [token["destination"]["storage"] for token in settings["tokens"]] == ["sops", "kubernetes"]
    parsed = Config.model_validate(settings)
    assert isinstance(parsed.tokens[0].destination, SopsDestination)
    assert isinstance(parsed.tokens[1].destination, KubernetesDestination)


@pytest.mark.parametrize("format", ["yaml", "json"])
def test_messages_render_set_fields_in_field_number_order(format: str) -> None:
    message = config_pb2.ClientTLS(server_uri="spiffe://agentplane/actions", ca_file="/ca/ca.crt")
    assert list(_render(format, message)) == ["ca_file", "server_uri"]


@pytest.mark.parametrize("format", ["yaml", "json"])
def test_message_maps_render_sorted_by_key_at_any_depth(format: str) -> None:
    # Python's protobuf iterates maps in a per-process order; 20 keys make an accidental sorted order unlikely.
    keys = [f"key-{index:02}" for index in reversed(range(20))]
    inner = config_format_fixture_pb2.Inner(labels=dict.fromkeys(keys, "v"))
    message = config_format_fixture_pb2.Outer(inners=dict.fromkeys(keys, inner), items=[inner])
    for key in keys:
        message.lists[key].extend(["b", "a"])
    rendered = _render(format, message)
    assert list(rendered["inners"]) == sorted(keys)
    assert list(rendered["inners"]["key-00"]["labels"]) == sorted(keys)
    assert list(rendered["items"][0]["labels"]) == sorted(keys)
    assert list(rendered["lists"]) == sorted(keys)
    assert rendered["lists"]["key-00"] == ["b", "a"]


@pytest.mark.parametrize("format", ["yaml", "json"])
def test_struct_keys_render_in_key_order_at_any_depth(format: str) -> None:
    keys = [f"key-{letter}" for letter in "mkbxcqadzhfp"]
    nested = {key: [dict.fromkeys(keys, 1)] for key in keys}
    executor = action_config_pb2.Executor(
        executor_kind=executor_kind_pb2.EXECUTOR_KIND_MCP, description="Test executor"
    )
    executor.config.update(nested)
    rendered = _render(format, executor)["config"]
    assert list(rendered) == sorted(keys)
    assert list(rendered["key-m"][0]) == sorted(keys)


@pytest.mark.parametrize("render", [json_config, compact_json_config])
def test_json_writes_64_bit_integers_as_numbers(render: Any) -> None:
    rendered = json.loads(render(config_format_fixture_pb2.Outer(size=2**40, sizes=[2**63])))
    assert rendered == {"size": 2**40, "sizes": [2**63]}


def test_yaml_keeps_64_bit_integers_quoted() -> None:
    # cdk8s formats YAML through JavaScript numbers, which can't hold 2**63 + 1.
    rendered = yaml_config(config_format_fixture_pb2.Outer(sizes=[2**63 + 1]))
    assert yaml.safe_load(rendered) == {"sizes": [str(2**63 + 1)]}


@pytest.mark.parametrize("render", [yaml_config, json_config, compact_json_config])
def test_integral_json_values_render_as_integers(render: Any) -> None:
    message = config_format_fixture_pb2.Outer()
    message.values["count"].number_value = 10
    message.values["ratio"].number_value = 1.5
    message.values["list"].list_value.values.add().number_value = 3
    rendered = render(message)
    assert "10.0" not in rendered
    decoded = yaml.safe_load(rendered) if render is yaml_config else json.loads(rendered)
    assert decoded == {"values": {"count": 10, "list": [3], "ratio": 1.5}}


@pytest.mark.parametrize("render", [yaml_config, json_config])
def test_messages_must_satisfy_their_rules(render: Any) -> None:
    # Each field is valid; only the message rule pairing the service SVID fields rejects it.
    message = config_pb2.ClientTLS(
        ca_file="/ca/ca.crt", server_uri="spiffe://agentplane/actions", cert_file="/tls/tls.crt"
    )
    with pytest.raises(protovalidate.ValidationError):
        render(message)


@pytest.mark.parametrize("render", [yaml_config, json_config])
def test_waived_required_fields_may_be_absent_but_keep_their_other_rules(render: Any) -> None:
    fragment = config_pb2.ClientTLS(ca_file="/ca/ca.crt")
    with pytest.raises(protovalidate.ValidationError):
        render(fragment)
    assert "server_uri" not in render(fragment, waive_required={"server_uri"})
    with pytest.raises(protovalidate.ValidationError):
        render(config_pb2.ClientTLS(ca_file="/ca/ca.crt", server_uri="not-spiffe"), waive_required={"server_uri"})
    with pytest.raises(protovalidate.ValidationError):
        render(config_pb2.ClientTLS(server_uri="spiffe://agentplane/actions"), waive_required={"server_uri"})


if __name__ == "__main__":
    pytest_bazel.main()
