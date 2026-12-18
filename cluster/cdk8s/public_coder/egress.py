"""Static OpenClaw's Agentplane egress attachment.

Only the relay holds the workload SVID. Credential values stay in the gateway's
isolated namespace; the app receives canonical placeholders under its existing env names.
"""

from pathlib import Path

from agentplane_m_egresscredential_crds.works.allegedly.m.agentplane import (
    EgressCredentialSpecForProvider,
    EgressCredentialSpecForProviderTargets,
    EgressCredentialSpecForProviderTargetsMethod,
)
from agentplane_m_policybinding_crds.works.allegedly.m.agentplane import PolicyBinding
from agentplane_m_policyset_crds.works.allegedly.m.agentplane import (
    PolicySet,
    PolicySetSpec,
    PolicySetSpecForProvider,
    PolicySetSpecForProviderRulesCredentialRef,
    PolicySetSpecForProviderRulesMethods,
)
from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ServiceAccount, k8s
from constructs import Construct
from google.protobuf.duration_pb2 import Duration

from agentplane.egress import sidecar_config
from agentplane.egress.sidecar.config_pb2 import Proxy, ProxyAuth, ProxyTransport, Settings
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import external_creds
from cluster.cdk8s.agentplane import actions, egress, platform_routes
from cluster.cdk8s.agentplane.egress_credentials import credential_external_secret
from cluster.cdk8s.agentplane.standing_caller import StandingCaller
from cluster.cdk8s.clickhouse import client
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.external_secrets.single_secret_store import single_secret_store
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.providers.agentplane.egress_credential import EgressCredential, Source
from cluster.cdk8s.providers.agentplane.policy_binding import git_owned_policy_binding_spec
from cluster.cdk8s.providers.agentplane.policy_set import Rule, follow_git_credentials
from cluster.cdk8s.providers.cilium.network_policy import IngressRule, NetworkPolicy
from cluster.cdk8s.settings_file import PodWiring, SettingsFile

NAMESPACE = "public-coder-agent"
LABELS = {"app.kubernetes.io/name": NAMESPACE}
SERVICE_ACCOUNT = "openclaw"
OPENCLAW = StandingCaller(
    ServiceAccountRef(namespace=NAMESPACE, name=SERVICE_ACCOUNT), identity="public-coder-openclaw"
)
GATEWAY = egress.proxy("agentplane-staging")
CA_BUNDLE_NAME = "agentplane-egress-ca"
POLICY = "public-coder-openclaw"
GITHUB_CREDENTIAL = "github-pat"
CLICKHOUSE_CREDENTIAL = "public-coder-clickhouse"
AIQUOTA_CREDENTIAL = "aiquota-read"
BRAVE_CREDENTIAL = "brave-search"
MATRIX_CREDENTIAL = "public-coder-matrix"
# The standing registration's Secret (cluster/cdk8s/haku/ui_egress.py declares Haku's), named after
# the Deployment. Nothing declares this one while the Deployment is at zero replicas: reviving it needs
# that registration and `public-coder-agent` in staging's `standing_workload_namespaces` first.
SVID_SECRET = "svid-public-coder-agent"
SVID_VOLUME = "agentplane-svid"
_SVID_DIR = Path("/var/run/agentplane-svid")
_TRUST_VOLUME = "agentplane-egress-ca"
_TRUST_DIR = Path("/etc/agentplane-egress-ca")
SIDECAR_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-egress-sidecar"
_SETTINGS_CONFIG_MAP = "openclaw-egress-sidecar"
_SETTINGS_VOLUME = "egress-sidecar-settings"
_SETTINGS_PATH = "/etc/agentplane-egress-sidecar/settings.yaml"


def add_relay_settings(scope: Construct) -> PodWiring:
    """The relay's settings ConfigMap, and what the Pod needs to mount it."""
    settings = Settings(
        idle_timeout=Duration(seconds=egress.IDLE_TIMEOUT_SECONDS),
        read_header_timeout=Duration(seconds=egress.READ_HEADER_TIMEOUT_SECONDS),
        proxy=Proxy(
            connect_handshake_timeout=Duration(seconds=egress.CONNECT_HANDSHAKE_TIMEOUT_SECONDS),
            max_connect_refusal_body_bytes=egress.MAX_CONNECT_REFUSAL_BODY_BYTES,
            address=GATEWAY.authority,
            transport=ProxyTransport(
                mode="tls",
                ca_file=str(_TRUST_DIR / egress.CA_BUNDLE_KEY),
                auth=ProxyAuth(
                    mode="spiffe", cert_file=str(_SVID_DIR / "tls.crt"), key_file=str(_SVID_DIR / "tls.key")
                ),
            ),
        ),
        platform_routes=platform_routes.listener(platform_routes.egress_rules(GATEWAY.pods.namespace)),
        listen_address=sidecar_config.LISTEN_ADDRESS,
        readiness_listen_address=sidecar_config.READINESS_LISTEN_ADDRESS,
    )
    return SettingsFile(
        scope,
        "egress-sidecar-settings",
        metadata=ApiObjectMetadata(name=_SETTINGS_CONFIG_MAP, namespace=NAMESPACE),
        content=yaml_config(settings),
        path=_SETTINGS_PATH,
    ).pod_wiring(volume_name=_SETTINGS_VOLUME, env=sidecar_config.CONFIG_FILE_ENV)


def relay_container(settings: PodWiring) -> k8s.Container:
    return k8s.Container(
        name="egress-sidecar",
        image=f"{SIDECAR_IMAGE}:unset",
        env=[settings.path_env],
        security_context=k8s.SecurityContext(
            run_as_non_root=True,
            run_as_user=1000,
            allow_privilege_escalation=False,
            capabilities=k8s.Capabilities(drop=["ALL"]),
        ),
        resources=container_resources(cpu="10m", memory="32Mi", memory_limit="128Mi"),
        readiness_probe=k8s.Probe(
            http_get=k8s.HttpGetAction(
                path=sidecar_config.READINESS_PATH, port=k8s.IntOrString.from_number(sidecar_config.READINESS_PORT)
            ),
            period_seconds=2,
            timeout_seconds=1,
            failure_threshold=1,
        ),
        volume_mounts=[
            k8s.VolumeMount(name=SVID_VOLUME, mount_path=str(_SVID_DIR), read_only=True),
            k8s.VolumeMount(name=_TRUST_VOLUME, mount_path=str(_TRUST_DIR), read_only=True),
            settings.mount,
        ],
    )


def relay_volumes() -> list[k8s.Volume]:
    return [
        k8s.Volume(name=SVID_VOLUME, secret=k8s.SecretVolumeSource(secret_name=SVID_SECRET, default_mode=0o440)),
        k8s.Volume(name=_TRUST_VOLUME, config_map=k8s.ConfigMapVolumeSource(name=CA_BUNDLE_NAME)),
    ]


def add_gateway_resources(
    scope: Construct, *, namespace: str, credentials_namespace: str, reader: ServiceAccount
) -> None:
    """Copy canonical credentials into Agentplane's isolated store through exact-secret stores."""
    scope = Construct(scope, "public-coder-openclaw-egress")
    _copied_credential(
        scope,
        reader=reader,
        namespace=namespace,
        credentials_namespace=credentials_namespace,
        credential=CLICKHOUSE_CREDENTIAL,
        source_namespace=client.NAMESPACE,
        secret=client.PUBLIC_CODER_CREDENTIALS,
        key=client.PASSWORD_KEY,
        description=f"The existing read-only ClickHouse {client.PUBLIC_CODER_USER} password. Present as the Basic password with that username.",
        target=EgressCredentialSpecForProviderTargets(
            header="Authorization", method=EgressCredentialSpecForProviderTargetsMethod.BASIC_PASSWORD
        ),
    )
    _copied_credential(
        scope,
        reader=reader,
        namespace=namespace,
        credentials_namespace=credentials_namespace,
        credential=MATRIX_CREDENTIAL,
        source_namespace="matrix",
        secret="public-coder-agent-matrix-bot-password",
        key="password",
        description="The existing public-coder Matrix bot login password, only in the exact login password field. Login responses can contain session tokens; this does not hide those from the client.",
        target=EgressCredentialSpecForProviderTargets(
            method=EgressCredentialSpecForProviderTargetsMethod.JSON_FIELD, field="password"
        ),
    )
    credential_external_secret(
        scope,
        namespace=credentials_namespace,
        target=BRAVE_CREDENTIAL,
        source="brave-search-api-key",
        key="api-key",
        store=external_creds.STORE_NAME,
    )
    EgressCredential(
        scope,
        f"credential-{BRAVE_CREDENTIAL}",
        metadata=ApiObjectMetadata(name=BRAVE_CREDENTIAL, namespace=namespace),
        definition=EgressCredentialSpecForProvider(
            description="The shared Brave Search API key, substituted only at Brave's API in X-Subscription-Token.",
            source=Source.secret_ref(name=BRAVE_CREDENTIAL, key="api-key"),
            targets=[
                EgressCredentialSpecForProviderTargets(
                    header="X-Subscription-Token", method=EgressCredentialSpecForProviderTargetsMethod.WHOLE_VALUE
                )
            ],
        ),
    )
    PolicySet(
        scope,
        "policy",
        metadata=ApiObjectMetadata(name=POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    Rule.egress(
                        hosts=["github.com", "api.github.com", "codeload.github.com"],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name=GITHUB_CREDENTIAL),
                    ),
                    Rule.egress(
                        hosts=[client.HTTP.fqdn],
                        cluster_internal=True,
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name=CLICKHOUSE_CREDENTIAL),
                    ),
                    Rule.egress(
                        hosts=["aiquota.allegedly.works"],
                        methods=[PolicySetSpecForProviderRulesMethods.GET],
                        paths=["/v1/quotas", "/v1/providers/*/raw"],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name=AIQUOTA_CREDENTIAL),
                    ),
                    Rule.egress(
                        hosts=["api.search.brave.com"],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name=BRAVE_CREDENTIAL),
                    ),
                    Rule.egress(
                        hosts=["matrix.allegedly.works"],
                        methods=[PolicySetSpecForProviderRulesMethods.POST],
                        paths=["/_matrix/client/v3/login"],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name=MATRIX_CREDENTIAL),
                    ),
                    Rule.egress(
                        hosts=[actions.service("agentplane-staging").fqdn],
                        cluster_internal=True,
                        methods=[PolicySetSpecForProviderRulesMethods.GET, PolicySetSpecForProviderRulesMethods.POST],
                        paths=[
                            "/mcp",
                            "/openapi.json",
                            "/v1/action-groups",
                            "/v1/action-groups/**",
                            "/v1/action-policy",
                            "/v1/action-requests",
                            "/v1/action-requests/**",
                        ],
                    ),
                ]
            ),
            reference_policies=follow_git_credentials(
                GITHUB_CREDENTIAL, CLICKHOUSE_CREDENTIAL, AIQUOTA_CREDENTIAL, BRAVE_CREDENTIAL, MATRIX_CREDENTIAL
            ),
        ),
    )
    PolicyBinding(
        scope,
        "binding",
        metadata=ApiObjectMetadata(name=POLICY, namespace=namespace),
        spec=git_owned_policy_binding_spec(
            subject=OPENCLAW.identity_subject(),
            policy_sets=[POLICY, egress.INFERENCE_EXPERIMENTS_POLICY, egress.PUBLIC_INTERNET_POLICY],
        ),
    )
    NetworkPolicy(
        scope,
        "gateway-network",
        metadata=ApiObjectMetadata(name=POLICY, namespace=namespace),
        endpoint_selector=GATEWAY.pods.selector,
        ingress=[
            IngressRule.from_endpoints(
                {
                    "k8s:io.kubernetes.pod.namespace": NAMESPACE,
                    **LABELS,
                    "io.cilium.k8s.policy.serviceaccount": SERVICE_ACCOUNT,
                },
                ports=[GATEWAY.pod_port],
            )
        ],
        egress=[client.HTTP.egress()],
    )
    NetworkPolicy(
        scope,
        "clickhouse-ingress",
        metadata=ApiObjectMetadata(name=POLICY, namespace=client.NAMESPACE),
        endpoint_selector=client.LABELS,
        ingress=[egress.proxy(namespace).pods.admit(client.HTTP.pod_port)],
    )


def _copied_credential(
    scope: Construct,
    *,
    reader: ServiceAccount,
    namespace: str,
    credentials_namespace: str,
    credential: str,
    source_namespace: str,
    secret: str,
    key: str,
    description: str,
    target: EgressCredentialSpecForProviderTargets,
) -> None:
    store = single_secret_store(
        scope, f"agentplane-{credential}", reader=reader, source_namespace=source_namespace, source_secret=secret
    )
    credential_external_secret(
        scope, namespace=credentials_namespace, target=credential, source=secret, key=key, store=store
    )
    EgressCredential(
        scope,
        f"credential-{credential}",
        metadata=ApiObjectMetadata(name=credential, namespace=namespace),
        definition=EgressCredentialSpecForProvider(
            description=description, source=Source.secret_ref(name=credential, key=key), targets=[target]
        ),
    )
