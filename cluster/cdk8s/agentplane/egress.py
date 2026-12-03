"""The central egress proxy, its interception CA/trust bundle, and the
EgressCredential resources and egress PolicySets it reads.
"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from pathlib import Path

from agentplane_m_egresscredential_crds.works.allegedly.m.agentplane import (
    EgressCredentialSpecForProvider,
    EgressCredentialSpecForProviderTargets,
    EgressCredentialSpecForProviderTargetsMethod,
)
from agentplane_m_policyset_crds.works.allegedly.m.agentplane import (
    PolicySet,
    PolicySetSpec,
    PolicySetSpecForProvider,
    PolicySetSpecForProviderRules,
    PolicySetSpecForProviderRulesCredentialRef,
    PolicySetSpecForProviderRulesMethods,
)
from cdk8s import ApiObjectMetadata, Duration, Size
from cdk8s_plus_34 import (
    ConfigMap,
    ContainerResources,
    Cpu,
    CpuResources,
    EnvValue,
    MemoryResources,
    Node,
    NodeLabelQuery,
    NodeTaintQuery,
    Role,
    RoleBinding,
    RolePolicyRule,
    Secret,
    Service,
    ServiceAccount,
    TaintEffect,
    Volume,
    k8s,
)
from constructs import Construct
from trust_manager_crds.io.cert_manager.trust import (
    Bundle,
    BundleSpec,
    BundleSpecSources,
    BundleSpecSourcesConfigMap,
    BundleSpecTarget,
    BundleSpecTargetAdditionalFormats,
    BundleSpecTargetAdditionalFormatsPkcs12,
    BundleSpecTargetConfigMap,
    BundleSpecTargetConfigMapMetadata,
    BundleSpecTargetNamespaceSelector,
    BundleSpecTargetNamespaceSelectorMatchExpressions,
)

from agentplane.crd_group import GROUP
from agentplane.egress.settings import APIServer, Settings
from agentplane.net.peertls.config import (
    APP_URI,
    EGRESS_PROXY_URI,
    LLM_INGRESS_URI,
    POLICY_CONTROLLER_URI,
    PolicyServicePeer,
)
from cluster.cdk8s import cilium, node_scheduling, public_web_pki
from cluster.cdk8s.agentplane import (
    actions,
    central_sampler,
    database,
    environment_service,
    llm_ingress,
    notifications,
    policy_controller,
    runner_gateway,
    workload_tls,
)
from cluster.cdk8s.agentplane.egress_credentials import BUILDBUDDY_API_KEY_SECRET, GITHUB_PAT_SECRET
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.kubernetes_account_ref import KubernetesAccountRef
from cluster.cdk8s.agentplane.service_workload import ServiceWorkload, add_service_workload
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.cert_manager import cluster_ca
from cluster.cdk8s.cert_manager.interception_ca import interception_root_ca
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.forgejo import app as forgejo  # a bare `app.HTTP` would not say whose
from cluster.cdk8s.home_assistant import app as home_assistant  # a bare `app.SERVICE` would not say whose
from cluster.cdk8s.litellm import endpoint as litellm
from cluster.cdk8s.litellm.credentials import CHEAP_EXPERIMENTS_KEY
from cluster.cdk8s.ollama import app as ollama
from cluster.cdk8s.probes import TlsGrpcHealth
from cluster.cdk8s.providers.agentplane.egress_credential import EgressCredential, Source
from cluster.cdk8s.providers.agentplane.policy_set import AutoApproveIf, Rule
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, IngressRule, NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

_PLACEHOLDER_TAG = "unset"  # always overridden by image-pins/kustomization.yaml
NAME = "egress"
_PROXY_IMAGE = "git.allegedly.works/ducktape-ci/agentplane-egress-proxy"
_LABELS = {"app.kubernetes.io/name": NAME}
PROXY_PORT = 8888
# The server idle timeout outlasts the sidecar's upstream connection pool (60 seconds).
IDLE_TIMEOUT_SECONDS = 120
READ_HEADER_TIMEOUT_SECONDS = 30
CONNECT_HANDSHAKE_TIMEOUT_SECONDS = 10
MAX_CONNECT_REFUSAL_BODY_BYTES = 64 * 1024
PROXY_MTLS_SECRET = "agentplane-egress-proxy-tls"
# The health service whose verdict is "the process answers", whatever the index says; keep equal to
# `LivenessService` in agentplane/postgres/probes/probes.go.
_LIVENESS_HEALTH_SERVICE = "livez"
_INFERENCE_READINESS_HEALTH_SERVICE = "inference"
# Where a sandbox's kubectl sends everything. Cluster-internal by definition, hence the rule below.
# Must equal localAPIServerHost in agentplane/policy_controller/internal/controller/account_use.go; the managed account
# admission policy refuses that controller's use sets naming any other host, which the controller's
# TestManagedAccountUseIsAdmitted envtest checks.
KUBERNETES_HOST = "kubernetes.default.svc.cluster.local"
# The in-cluster Forgejo, plain HTTP, so the proxy reads the request without bumping TLS.
# It is the name to prefer: the public name below would hairpin out through the Gateway and back
# for a Service one hop away.
FORGEJO_HOST = forgejo.HTTP.fqdn
# The same Service under the shorter names its search path resolves (haku-ci's runners spell it
# `forgejo-http.forgejo`). The proxy matches a request's host on the exact string,
# so a spelling left out is refused `no-rule` although it dials the same address.
FORGEJO_HOST_ALIASES = (forgejo.HTTP.host, f"{forgejo.HTTP.name}.{forgejo.HTTP.pods.namespace}")
# Forgejo by its public name: HTTPS through the Gateway, resolving to public addresses.
FORGEJO_PUBLIC_HOST = "git.allegedly.works"
# Home Assistant's in-cluster Service, plain HTTP. The proxy matches requests on this exact string.
HOME_ASSISTANT_HOST = home_assistant.SERVICE.fqdn
# The trust bundles' ConfigMap key.
CA_BUNDLE_KEY = "ca-certificates.crt"
# The workload CA, which verifies the forward listener's client SVIDs and the proxy's own SVID.
_SVID_CA_FILE = f"/etc/agentplane-egress/svid-ca/{cluster_ca.BUNDLE_KEY}"
_SVID_DIR = "/etc/agentplane-egress/svid"
# The proxy's own SVID: its forward listener's serving leaf and its client certificate to PolicyService.
_SVID = workload_tls.MountedCertificate(
    cert_file=f"{_SVID_DIR}/tls.crt", key_file=f"{_SVID_DIR}/tls.key", ca_file=_SVID_CA_FILE
)
# The sandbox bundle's roots again, as the PKCS12 trust store a JVM reads.
JAVA_TRUST_STORE_KEY = "ca-certificates.p12"
_UPSTREAM_CA_DIR = "/etc/agentplane-egress/upstream-ca"
# The automounted API-server token the proxy's own client uses; kubelet rotates it in place.
_API_SERVER_TOKEN_FILE = "/var/run/secrets/kubernetes.io/serviceaccount/token"

# The egress PolicySets created below that every environment ships. A name is exported
# because a preset or an explicit grant refers to the policy by name; each lives with the
# construct that creates it, so renaming or dropping a policy is a change in one file.
BASIC_POLICY = "basic-identity"
PACKAGES_POLICY = "packages"
INFERENCE_EXPERIMENTS_POLICY = "inference-experiments"
GITHUB_AGENTYDRAGON_AGENT_POLICY = "github-agentydragon-agent"
GITHUB_CLONE_POLICY = "github-clone"
GITHUB_ACTIONS_LOGS_POLICY = "github-actions-logs"
BUILDBUDDY_POLICY = "buildbuddy"
PUBLIC_CODER_VISUALS_POLICY = "public-coder-pr-visuals"
PUBLIC_INTERNET_POLICY = "public-internet"
# What the app grants every new sandbox before the caller's own picks. Platform operations and
# inference experiments are granted independently: the latter is a fleet default, not part of the
# basic Agentplane platform policy.
DEFAULT_POLICIES = (BASIC_POLICY, INFERENCE_EXPERIMENTS_POLICY)


_DEFAULT_MEMORY_REQUEST = Size.mebibytes(256)
_DEFAULT_MEMORY_LIMIT = Size.gibibytes(1)


def _pods(namespace: str) -> Pods:
    return Pods(namespace=namespace, labels=tuple(_LABELS.items()))


def proxy(namespace: str) -> ServiceRef:
    """The mTLS forward proxy every Sandbox sidecar sends its traffic through."""
    return ServiceRef(name=NAME, port=Port(name="proxy", number=PROXY_PORT), pods=_pods(namespace))


def admin(namespace: str) -> ServiceRef:
    """The admin API the app calls, on a Service of its own."""
    return ServiceRef(name=f"{NAME}-admin", port=Port(name="admin", number=8081), pods=_pods(namespace))


_INFERENCE_SERVICE_NAME = "egress-inference"
_INFERENCE_LABEL = {"agentplane.allegedly.works/inference": "enabled"}


def inference_service(namespace: str) -> ServiceRef:
    """The independently routed inference listener on central egress Pods."""
    labels = {**_LABELS, **_INFERENCE_LABEL}
    return ServiceRef(
        name=_INFERENCE_SERVICE_NAME,
        port=Port(name="inference", number=llm_ingress.RPC_PORT),
        pods=Pods(namespace=namespace, labels=tuple(labels.items())),
    )


def add_runner_egress_network_policy(scope: Construct, *, policy: str, endpoint: ServiceRef) -> None:
    """The fleet proxy fence is additive to the proxy's own network policy."""
    namespace = endpoint.pods.namespace
    NetworkPolicy(
        scope,
        f"{policy}-proxy-egress",
        metadata=ApiObjectMetadata(name=f"{endpoint.name}-{policy}-proxy", namespace=namespace),
        endpoint_selector=proxy(namespace).pods.selector,
        egress=[endpoint.egress()],
    )


def kubernetes_account_rule(account: KubernetesAccountRef) -> PolicySetSpecForProviderRules:
    """The API server, acting as `account` by impersonation: an account's one-rule use set.

    No method or path list: what an agent may read or write is the API server's answer for the
    account, and narrowing verbs here would be a second, weaker copy of RBAC that drifts from it.
    """
    return Rule.egress(
        hosts=[KUBERNETES_HOST],
        cluster_internal=True,
        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name=account.credential_name),
    )


def _egress_credentials(scope: Construct, *, namespace: str) -> None:
    EgressCredential(
        scope,
        "egresscredential-github-pat",
        metadata=ApiObjectMetadata(name="github-pat", namespace=namespace),
        definition=EgressCredentialSpecForProvider(
            description=(
                "A GitHub personal access token belonging to the bot account agentydragon-agent. "
                "Requests carrying it act as that account and are attributable to it. The proxy does "
                "not narrow what the token itself may do — the rule's hosts and methods are the only "
                "limit it adds, so treat anything the token can reach on those hosts as reachable."
            ),
            source=Source.secret_ref(name=GITHUB_PAT_SECRET, key="token"),
            targets=[
                EgressCredentialSpecForProviderTargets(
                    header="Authorization",
                    method=EgressCredentialSpecForProviderTargetsMethod.SCHEME_TOKEN,
                    scheme="Bearer",
                ),
                EgressCredentialSpecForProviderTargets(
                    header="Authorization", method=EgressCredentialSpecForProviderTargetsMethod.BASIC_PASSWORD
                ),
            ],
        ),
    )

    EgressCredential(
        scope,
        "egresscredential-buildbuddy",
        metadata=ApiObjectMetadata(name=BUILDBUDDY_POLICY, namespace=namespace),
        definition=EgressCredentialSpecForProvider(
            description=(
                "The shared BuildBuddy API key, copied into this environment's isolated egress-credentials "
                "namespace by ESO. BuildBuddy uses this key for its JSON-over-HTTP API and gRPC services, "
                "presented as the literal value of the `x-buildbuddy-api-key` header/metadata entry. Its "
                "authority is the account's BuildBuddy permissions; the egress policy limits where it is sent."
            ),
            source=Source.secret_ref(name=BUILDBUDDY_API_KEY_SECRET, key="api-key"),
            targets=[
                EgressCredentialSpecForProviderTargets(
                    header="x-buildbuddy-api-key", method=EgressCredentialSpecForProviderTargetsMethod.WHOLE_VALUE
                )
            ],
        ),
    )

    for name, source, description in (
        (
            "ollama",
            ollama.DIRECT_TOKEN,
            f"Direct Ollama inference and model metadata at http://{ollama.AUTH_PROXY.authority}. "
            "Uses the existing token-authenticated proxy, not the unauthenticated Ollama port. "
            "Shared local GPUs; avoid unbounded or concurrent load experiments.",
        ),
        (
            "litellm-cheap-experiments",
            CHEAP_EXPERIMENTS_KEY,
            f"The shared LiteLLM cheap-experiments virtual key at {litellm.API_BASE}. "
            "LiteLLM enforces its model allowlist and shared spending budget; this is not an admin key.",
        ),
    ):
        EgressCredential(
            scope,
            f"egresscredential-{name}",
            metadata=ApiObjectMetadata(name=name, namespace=namespace),
            definition=EgressCredentialSpecForProvider(
                description=description,
                source=Source.secret_ref(name=source.secret.name, key=source.key),
                targets=[
                    EgressCredentialSpecForProviderTargets(
                        header="Authorization",
                        method=EgressCredentialSpecForProviderTargetsMethod.SCHEME_TOKEN,
                        scheme="Bearer",
                    )
                ],
            ),
        )


def _egress_policies(scope: Construct, *, namespace: str, litellm_host: str, litellm_cluster_internal: bool) -> None:
    PolicySet(
        scope,
        "egresspolicy-inference-experiments",
        metadata=ApiObjectMetadata(name=INFERENCE_EXPERIMENTS_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    Rule.egress(
                        hosts=[ollama.AUTH_PROXY.fqdn],
                        cluster_internal=True,
                        methods=[PolicySetSpecForProviderRulesMethods.GET],
                        paths=["/api/tags", "/api/ps", "/api/version", "/v1/models"],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name="ollama"),
                    ),
                    Rule.egress(
                        hosts=[ollama.AUTH_PROXY.fqdn],
                        cluster_internal=True,
                        methods=[PolicySetSpecForProviderRulesMethods.POST],
                        paths=[
                            "/api/show",
                            "/api/chat",
                            "/api/generate",
                            "/api/embed",
                            "/api/embeddings",
                            "/v1/chat/completions",
                            "/v1/completions",
                            "/v1/responses",
                            "/v1/embeddings",
                        ],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name="ollama"),
                    ),
                    Rule.egress(
                        hosts=[litellm_host],
                        cluster_internal=litellm_cluster_internal,
                        methods=[PolicySetSpecForProviderRulesMethods.GET],
                        paths=["/v1/models", "/models", "/model/info"],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name="litellm-cheap-experiments"),
                    ),
                    Rule.egress(
                        hosts=[litellm_host],
                        cluster_internal=litellm_cluster_internal,
                        methods=[PolicySetSpecForProviderRulesMethods.POST],
                        paths=[
                            "/v1/chat/completions",
                            "/v1/completions",
                            "/v1/responses",
                            "/v1/messages",
                            "/v1/messages/count_tokens",
                            "/v1/embeddings",
                            "/v1/audio/transcriptions",
                        ],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name="litellm-cheap-experiments"),
                    ),
                ]
            )
        ),
    )
    # Available for explicit grants only: no defaults, presets or standing bindings opt in.
    PolicySet(
        scope,
        "public-internet-policy",
        metadata=ApiObjectMetadata(name=PUBLIC_INTERNET_POLICY, namespace=namespace),
        spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(rules=[Rule.egress(hosts=["*"])])),
    )
    basic_action_rules = [
        # These caller-authorized Action adapters use the same Dispatcher/Discovery APIs at the
        # effective caller's own authority. The receivers check the caller UID and resource
        # ownership; this exact list grants no provisioning, broker or unrelated Actions.
        AutoApproveIf.exact_actions(
            actions={
                "environments": ["get", "list", "resume"],
                "sessions": [
                    "cancel_input",
                    "create",
                    "get",
                    "interrupt_turn",
                    "observe_input",
                    "read_turns",
                    "submit_input",
                ],
            }
        )
    ]
    PolicySet(
        scope,
        "egresspolicy-basic",
        metadata=ApiObjectMetadata(name=BASIC_POLICY, namespace=namespace),
        spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(rules=basic_action_rules)),
    )
    PolicySet(
        scope,
        "egresspolicy-packages",
        metadata=ApiObjectMetadata(name=PACKAGES_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    # The package and toolchain mirrors a box needs to install anything: without them
                    # `pip install`, `npm install`, a cargo fetch, a Go module fetch and every Bazel download fail in a
                    # sandbox whose whole purpose is running commands.
                    #
                    # No credentialRef: these are public, unauthenticated reads, so there is nothing to
                    # substitute and a compromised box gains no identity here. That is also why the
                    # methods are narrowed, unlike the Kubernetes and Forgejo rules -- with no
                    # credential behind it, GET and HEAD genuinely bound what this admits rather than
                    # bounding the request while the authority stays whole. HEAD is here because an OCI
                    # pull checks a manifest with it before fetching.
                    #
                    # Deliberately absent: `codeload.github.com` and the `objects`/`release-assets`
                    # githubusercontent hosts, which are where an `http_archive` of a GitHub tag
                    # actually downloads from. They belong with the GitHub policy below, whose rule
                    # substitutes a PAT on the same hosts; claude-ai's boxes, which are not bound to
                    # it, get them without a credential from `github-downloads`
                    # (actions_staging_policies.py).
                    Rule.egress(
                        hosts=[
                            # keep-sorted start
                            "bcr.bazel.build",
                            "cache.nixos.org",
                            "channels.nixos.org",
                            "code.forgejo.org",
                            "data.forgejo.org",
                            "dl.google.com",
                            "files.pythonhosted.org",
                            "ftp.gnu.org",
                            # Base images Bazel's rules_oci pulls (mirror.gcr.io fronts Docker Hub).
                            "gcr.io",
                            "ghcr.io",
                            "go.dev",
                            "index.crates.io",
                            "mirror.gcr.io",
                            "nixos.org",
                            "nodejs.org",
                            # ghcr.io redirects blob reads here, so a pull fails without it. A
                            # githubusercontent host in this policy rather than the GitHub one because
                            # it carries container layers, not repository content, and needs no token.
                            "pkg-containers.githubusercontent.com",
                            "proxy.golang.org",
                            "pypi.org",
                            "registry.npmjs.org",
                            "releases.bazel.build",
                            "snapshot.debian.org",
                            "static.crates.io",
                            "static.rust-lang.org",
                            # keep-sorted end
                        ],
                        methods=[PolicySetSpecForProviderRulesMethods.GET, PolicySetSpecForProviderRulesMethods.HEAD],
                    ),
                    # proxy.golang.org answers a module zip with a signed redirect into its own bucket, so
                    # a Go module fetch fails without it. Only that bucket: the host serves every GCS bucket.
                    Rule.egress(
                        hosts=["storage.googleapis.com"],
                        methods=[PolicySetSpecForProviderRulesMethods.GET, PolicySetSpecForProviderRulesMethods.HEAD],
                        paths=["/proxy-golang-org-prod/**"],
                    ),
                ]
            )
        ),
    )
    PolicySet(
        scope,
        "egresspolicy-github-agentydragon-agent",
        metadata=ApiObjectMetadata(name=GITHUB_AGENTYDRAGON_AGENT_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    # The bot across GitHub's REST API and git protocol, including the verbs that let it
                    # finish a change it already opened: PATCH on a pull request's body, PUT on
                    # `update-branch` and `merge`, DELETE on a review comment or a head branch. GET and POST
                    # alone leave a sandbox that can file a PR and cannot correct one; the first time it
                    # mattered it worked around the refusal by commenting beside a stale description instead
                    # of editing it, which costs the reviewer more than the edit (#10625).
                    #
                    # DELETE deserves a look, because it is the verb that destroys. It is here deliberately:
                    # an unpathed rule that substitutes a write-capable PAT does not bound what the bot may
                    # do, only how it asks, so a verb list narrower than the Secret behind it is a second,
                    # weaker copy of that boundary rather than the boundary. A real limit here would be
                    # paths, which this rule has never carried; if one is wanted, add paths, do not trim
                    # verbs.
                    Rule.egress(
                        hosts=["api.github.com", "github.com", "codeload.github.com", "*.githubusercontent.com"],
                        methods=[
                            PolicySetSpecForProviderRulesMethods.GET,
                            PolicySetSpecForProviderRulesMethods.POST,
                            PolicySetSpecForProviderRulesMethods.PUT,
                            PolicySetSpecForProviderRulesMethods.PATCH,
                            PolicySetSpecForProviderRulesMethods.DELETE,
                        ],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name="github-pat"),
                    )
                ]
            )
        ),
    )
    PolicySet(
        scope,
        "egresspolicy-github-actions-logs",
        metadata=ApiObjectMetadata(name=GITHUB_ACTIONS_LOGS_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    # A workflow run's job logs (`GET .../actions/jobs/{id}/logs`) and artifacts
                    # (`GET .../actions/artifacts/{id}/zip`) answer from api.github.com with a 302 to
                    # a presigned Azure Blob Storage URL rather than the log bytes themselves; without
                    # this, following that redirect fails and a sandbox reviewing its own PR's CI
                    # cannot read why a check failed. The URL's SAS token is in the query string, not
                    # a header, so there is nothing for the PAT substitution to attach and no
                    # credentialRef here -- this is the same shape as `packages` below. GET-only:
                    # retrieving a log or artifact archive, never uploading one.
                    Rule.egress(hosts=["*.blob.core.windows.net"], methods=[PolicySetSpecForProviderRulesMethods.GET])
                ]
            )
        ),
    )
    PolicySet(
        scope,
        "egresspolicy-public-coder-pr-visuals",
        metadata=ApiObjectMetadata(name=PUBLIC_CODER_VISUALS_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    # PR visual review publishes public before/after screenshots under this path.
                    # No credential is sent: GET-only for the report and its image assets, not
                    # general access to the S3 host or arbitrary object storage operations.
                    Rule.egress(
                        hosts=["s3.allegedly.works"],
                        methods=[PolicySetSpecForProviderRulesMethods.GET],
                        paths=["/pr-visuals/**"],
                    )
                ]
            )
        ),
    )
    PolicySet(
        scope,
        "egresspolicy-buildbuddy",
        metadata=ApiObjectMetadata(name=BUILDBUDDY_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    # app.buildbuddy.io serves the HTTP API (including invocation details and logs);
                    # remote.buildbuddy.io serves Build Event Service, Remote Execution and remote cache.
                    # The API key itself limits BuildBuddy authority to the account's configured access.
                    Rule.egress(
                        hosts=["app.buildbuddy.io", "remote.buildbuddy.io"],
                        credential_ref=PolicySetSpecForProviderRulesCredentialRef(name=BUILDBUDDY_POLICY),
                    )
                ]
            )
        ),
    )
    PolicySet(
        scope,
        "egresspolicy-github-clone",
        metadata=ApiObjectMetadata(name=GITHUB_CLONE_POLICY, namespace=namespace),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    # `git clone`/`fetch` over the smart-HTTP protocol: ref discovery (GET) then the
                    # pack negotiation and transfer (POST), for a repository addressed with or without
                    # the `.git` suffix. Only github.com serves this protocol -- the CDN hosts in
                    # `github-downloads` never see it. No credentialRef: this is the anonymous surface
                    # any unauthenticated client has for a public repository, so a sandbox holding it
                    # gains no identity, only the ability to attempt the same request GitHub already
                    # answers for a public repo (or 401s/404s for a private one it has no other access
                    # to).
                    Rule.egress(
                        hosts=["github.com"],
                        methods=[PolicySetSpecForProviderRulesMethods.GET, PolicySetSpecForProviderRulesMethods.POST],
                        paths=[
                            "/*/*.git/info/refs",
                            "/*/*.git/git-upload-pack",
                            "/*/*/info/refs",
                            "/*/*/git-upload-pack",
                        ],
                    )
                ]
            )
        ),
    )


class Egress(Construct):
    """The central egress proxy: ServiceAccount, RBAC, Deployment, Services,
    PodDisruptionBudget, and the EgressCredential and PolicySet resources it reads.
    Fleet CA issuance, trust bundles, and Cilium policy are added separately.
    """

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        database_url: EnvValue,
        runners: Pods,
        litellm_host: str | None = None,
        litellm_cluster_internal: bool = True,
        inference_enabled: bool = False,
        inference_litellm_url: str = litellm.API_BASE,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = "forgejo-images-creds",
        container_env: Mapping[str, EnvValue] | None = None,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
        tls_passthrough_services: Sequence[ServiceRef] = (),
    ) -> None:
        """`runners` are the runner Pods, which the proxy admits."""
        super().__init__(scope, id)
        self.env = env
        self.database_url = database_url
        self.proxy = proxy(env.namespace)
        self.admin = admin(env.namespace)
        self.runners = runners
        self.placement = placement
        self.registry_secret_name = registry_secret_name
        self.container_env = container_env or {}
        self.memory_request = memory_request
        self.memory_limit = memory_limit
        self.inference_enabled = inference_enabled
        if inference_enabled and env.llm_ingress.litellm_key_secret_name is None:
            raise ValueError("embedded inference requires the configured LiteLLM key Secret")

        workload_tls.certificate(
            self,
            "svid-listener-certificate",
            env,
            name="agentplane-egress-proxy",
            secret_name=PROXY_MTLS_SECRET,
            uri=EGRESS_PROXY_URI,
        )

        settings = Settings(
            idle_timeout_seconds=IDLE_TIMEOUT_SECONDS,
            read_header_timeout_seconds=READ_HEADER_TIMEOUT_SECONDS,
            rules_namespace=env.namespace,
            credentials_namespace=env.egress.credentials_namespace,
            allowed_service_account_namespaces=frozenset((env.namespace, *env.egress.external_workload_namespaces)),
            admin_grpc_service_callers=frozenset({APP_URI}),
            ca_cert=Path("/etc/agentplane-egress/ca/tls.crt"),
            ca_key=Path("/etc/agentplane-egress/ca/tls.key"),
            upstream_ca_file=Path(f"{_UPSTREAM_CA_DIR}/{CA_BUNDLE_KEY}"),
            # Where kubernetesServiceAccount credentials impersonate, with the proxy's own bearer. What
            # it may impersonate there is kubernetes_accounts.py's Role, not this.
            local_api_server=APIServer(host=KUBERNETES_HOST, port=443, token_file=Path(_API_SERVER_TOKEN_FILE)),
            tls_passthrough_targets=[
                service.authority
                for service in (
                    self.admin,
                    *tls_passthrough_services,
                    *((inference_service(env.namespace),) if inference_enabled else ()),
                )
            ],
            forward=_SVID.spiffe_listener(self.proxy.pod_port),
            policy_service=PolicyServicePeer(
                target=policy_controller.tls_service(env.namespace).authority,
                tls=_SVID.client_tls(POLICY_CONTROLLER_URI, client_uri=EGRESS_PROXY_URI),
            ),
            admin_listen_address=f"0.0.0.0:{self.admin.pod_port}",
            log_levels={},
        )
        settings_file = SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name=f"{NAME}-go-settings", namespace=env.namespace),
            content=yaml_config(settings),
            # A directory of its own: the CA volumes mount under /etc/agentplane-egress, and nothing
            # can mount inside a read-only ConfigMap volume.
            path="/etc/agentplane-egress/settings/settings.yaml",
        )
        workload = self._add_workload(settings_file)
        inference_settings = None
        if inference_enabled:
            inference_tls = workload_tls.service_certificate(
                self,
                env,
                container=workload.container,
                name=_INFERENCE_SERVICE_NAME,
                uri=LLM_INGRESS_URI,
                mount_path="/run/agentplane/egress-inference-tls",
            )
            inference_static_settings = llm_ingress.settings_for(
                env,
                inference_tls,
                litellm_url=inference_litellm_url,
            )
            inference_settings = SettingsFile(
                self,
                "inference-settings",
                metadata=ApiObjectMetadata(name=f"{_INFERENCE_SERVICE_NAME}-settings", namespace=env.namespace),
                content=yaml_config(inference_static_settings),
                path="/etc/agentplane-egress/inference/settings.yaml",
            )
            inference_settings.mount_into(workload.container, env=inference_static_settings.config_file_env)
            catalog_enabled = inference_static_settings.codex_model_catalog_file is not None
            if catalog_enabled:
                catalog = Volume.from_config_map(
                    self,
                    "inference-codex-models-volume",
                    ConfigMap.from_config_map_name(
                        self, "inference-codex-models", llm_ingress.CODEX_CATALOG_CONFIG_MAP
                    ),
                    name="inference-codex-models",
                )
                workload.container.mount(str(llm_ingress.CODEX_CATALOG_PATH.parent), catalog, read_only=True)
            inference_ref = inference_service(env.namespace)
            k8s.KubeService(
                self,
                "service-inference",
                metadata=k8s.ObjectMeta(name=_INFERENCE_SERVICE_NAME, namespace=env.namespace),
                spec=k8s.ServiceSpec(
                    selector=inference_ref.pods.selector,
                    ports=[inference_ref.k8s_service_port()],
                    type="ClusterIP",
                    external_i_ps=[],
                ),
            )
        self._add_rbac(workload.account)
        Service(
            self,
            "service-admin",
            metadata=ApiObjectMetadata(name=self.admin.name, namespace=env.namespace),
            selector=workload.deployment,
            ports=[self.admin.service_port()],
        )
        _egress_credentials(self, namespace=env.namespace)
        _egress_policies(
            self,
            namespace=env.namespace,
            litellm_host=litellm_host or litellm.SERVICE.fqdn,
            litellm_cluster_internal=litellm_cluster_internal,
        )

    def add_platform_resources(self) -> None:
        """Add fleet CA issuance, trust bundle, and Cilium network admission."""
        self._add_certificate_and_bundle()
        self._add_upstream_bundle()
        self._add_network_policy(self.runners)

    def _add_rbac(self, service_account: ServiceAccount) -> None:
        # Credential declarations and the ServiceAccounts behind workload SVIDs are Kubernetes resources.
        role_rules = [
            RolePolicyRule(resources=[custom_resource(GROUP, "sandboxes")], verbs=["get", "list", "watch"]),
            RolePolicyRule(resources=[custom_resource("", "serviceaccounts")], verbs=["get"]),
        ]
        role = Role(self, "role", metadata=ApiObjectMetadata(name=NAME, namespace=self.env.namespace), rules=role_rules)
        RoleBinding(
            self, "rolebinding", metadata=ApiObjectMetadata(name=NAME, namespace=self.env.namespace), role=role
        ).add_subjects(service_account)

    def _add_certificate_and_bundle(self) -> None:
        # The interception root the proxy issues leaves from, separate from the cluster's
        # internal CA. Published as a ConfigMap of the same
        # name, which every sandbox Pod mounts over its system bundle and as its Java trust
        # store (sandbox_pod.py).
        interception_root_ca(
            self,
            name="agentplane-egress-root-ca",
            namespace=self.env.namespace,
            secret_name=self.env.egress.ca_secret_name,
            bundle_name=self.env.egress.ca_secret_name,
            description=f"Trust bundle for {self.env.namespace} runner HTTPS traffic intercepted by the egress proxy",
            target_namespaces=(self.env.namespace, *self.env.egress.external_workload_namespaces),
            # With no password, trust-manager writes the PKCS12 store with neither encryption
            # nor a MAC, which a JVM loads when it is given no password either.
            additional_formats=BundleSpecTargetAdditionalFormats(
                pkcs12=BundleSpecTargetAdditionalFormatsPkcs12(key=JAVA_TRUST_STORE_KEY)
            ),
        )

    def _add_upstream_bundle(self) -> Bundle:
        """What this proxy verifies destinations against, as distinct from what a runner trusts.

        The runner's bundle carries the interception root, because the proxy is what answers it.
        This one must not: the proxy is that interceptor, and it dials the real destination. What it
        needs instead is the cluster's own CA, since a `clusterInternal` rule reaches the API
        server, whose serving certificate no public root signs.

        `kube-root-ca.crt` is the ConfigMap kube-controller-manager publishes into every namespace,
        and is the Kubernetes CA -- not `cluster-root-ca-secret`, which is cert-manager's own root
        for issuing internal leaves and signs nothing the API server presents.
        """
        return Bundle(
            self,
            "upstream-bundle",
            metadata=ApiObjectMetadata(name=f"{self.env.namespace}-egress-upstream-ca"),
            spec=BundleSpec(
                sources=[
                    BundleSpecSources(use_default_c_as=True),
                    BundleSpecSources(config_map=BundleSpecSourcesConfigMap(name="kube-root-ca.crt", key="ca.crt")),
                ],
                target=BundleSpecTarget(
                    config_map=BundleSpecTargetConfigMap(
                        key=CA_BUNDLE_KEY,
                        metadata=BundleSpecTargetConfigMapMetadata(
                            annotations={
                                "description": (
                                    f"Trust bundle the {self.env.namespace} egress proxy verifies "
                                    "destinations with: public roots plus this cluster's CA"
                                )
                            }
                        ),
                    ),
                    namespace_selector=BundleSpecTargetNamespaceSelector(
                        match_expressions=[
                            BundleSpecTargetNamespaceSelectorMatchExpressions(
                                key="kubernetes.io/metadata.name", operator="In", values=[self.env.namespace]
                            )
                        ]
                    ),
                ),
            ),
        )

    def _add_workload(self, settings: SettingsFile) -> ServiceWorkload:
        ca_secret = Secret.from_secret_name(self, "ca-secret-ref", self.env.egress.ca_secret_name)
        ca_volume = Volume.from_secret(self, "ca-volume", ca_secret, name="ca")
        upstream_ca_volume = Volume.from_config_map(
            self,
            "upstream-ca-volume",
            ConfigMap.from_config_map_name(self, "upstream-ca-ref", f"{self.env.namespace}-egress-upstream-ca"),
            name="upstream-ca",
        )
        svid_secret = Secret.from_secret_name(self, "svid-secret-ref", PROXY_MTLS_SECRET)
        svid_volume = Volume.from_secret(self, "svid-volume", svid_secret, name="svid")
        svid_ca_volume = Volume.from_config_map(
            self,
            "svid-ca-volume",
            ConfigMap.from_config_map_name(self, "svid-ca-ref", cluster_ca.WORKLOAD_BUNDLE),
            name="svid-ca",
        )

        zones = self.env.egress.zones
        extra_ports = [self.admin.container_port()]
        if self.inference_enabled:
            extra_ports.append(llm_ingress.service(self.env.namespace).container_port())
        health = TlsGrpcHealth(
            port=self.admin.pod_port,
            ca_file=_SVID_CA_FILE,
            server_uri=EGRESS_PROXY_URI,
            liveness_service=_LIVENESS_HEALTH_SERVICE,
            readiness_service=_INFERENCE_READINESS_HEALTH_SERVICE if self.inference_enabled else None,
        )
        env_variables = {
            Settings.database_url_env: self.database_url,
            "SSL_CERT_FILE": EnvValue.from_value(public_web_pki.CA_FILE),
            **self.container_env,
        }
        if self.inference_enabled:
            key_secret_name = self.env.llm_ingress.litellm_key_secret_name
            if key_secret_name is None:
                raise ValueError("embedded inference requires the configured LiteLLM key Secret")
            env_variables[llm_ingress.Settings.litellm_key_env] = (
                SecretRef(namespace=self.env.namespace, name=key_secret_name)
                .key("api-key")
                .env_value(self, "inference-litellm-key")
            )
        workload = add_service_workload(
            self,
            self.env,
            serves=[self.proxy],
            container="proxy",
            image=f"{_PROXY_IMAGE}:{_PLACEHOLDER_TAG}",
            env_variables=env_variables,
            extra_ports=extra_ports,
            readiness=health.readiness(),
            liveness=health.liveness(initial_delay_seconds=30),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(50)),
                memory=MemoryResources(request=self.memory_request, limit=self.memory_limit),
            ),
            termination_grace=Duration.seconds(60),
            startup=health.startup(),
            tolerate_control_plane=True,
            placement=self.placement if zones is None else None,
            replica_profile=self.env.egress.replicas,
            traffic_distribution=self.env.egress.traffic_distribution,
            telemetry_enabled=True,
            registry_secret_name=self.registry_secret_name,
            additional_pod_labels=_INFERENCE_LABEL if self.inference_enabled else None,
        )
        if zones is not None:
            workload.deployment.scheduling.attract(
                Node.labeled(NodeLabelQuery.in_(node_scheduling.ZONE_LABEL, list(zones)))
            )
            workload.deployment.scheduling.tolerate(
                Node.tainted(
                    NodeTaintQuery.exists(node_scheduling.CONTROL_PLANE_TAINT_KEY, effect=TaintEffect.NO_SCHEDULE)
                )
            )
            node_scheduling.set_topology_spread(workload.deployment, node_scheduling.zone_spread(zones, _LABELS))
        workload.container.mount("/etc/agentplane-egress/ca", ca_volume, read_only=True)
        workload.container.mount(_UPSTREAM_CA_DIR, upstream_ca_volume, read_only=True)
        public_web_pki.mount(self, workload.container)
        workload.container.mount(_SVID_DIR, svid_volume, read_only=True)
        workload.container.mount("/etc/agentplane-egress/svid-ca", svid_ca_volume, read_only=True)
        settings.mount_into(workload.container, env=Settings.config_file_env)
        return workload

    def _add_network_policy(self, runners: Pods) -> None:
        namespace = self.env.namespace
        NetworkPolicy(
            self,
            "networkpolicy",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            endpoint_selector=self.proxy.pods.selector,
            ingress=[
                # Runner Pods, and the sandbox Actions' command boxes. command_sandbox.py imports this
                # module, so its Pods are named here.
                IngressRule.from_endpoints(
                    runners.cilium, cilium.endpoint_labels(namespace, "sandbox"), ports=[self.proxy.pod_port]
                ),
                IngressRule.from_endpoints(cilium.endpoint_labels(namespace, "app"), ports=[self.admin.pod_port]),
                IngressRule.from_endpoints(self.proxy.pods.cilium, ports=[self.admin.pod_port]),
                *(
                    [
                        central_sampler.pods(namespace).admit(llm_ingress.RPC_PORT),
                        IngressRule.from_endpoints(self.proxy.pods.cilium, ports=[llm_ingress.RPC_PORT]),
                    ]
                    if self.inference_enabled
                    else []
                ),
            ],
            egress=[
                database.egress(namespace),
                self.admin.egress(),
                EgressRule.to_entities(Entity.KUBE_APISERVER),
                llm_ingress.service(namespace).egress(),
                *([inference_service(namespace).egress()] if self.inference_enabled else []),
                actions.service(namespace).egress(),
                runner_gateway.sessions_service(namespace).egress(),
                environment_service.environments_service(namespace).egress(),
                notifications.service(namespace).egress(),
                policy_controller.tls_service(namespace).egress(),
                forgejo.HTTP.egress(),
                ollama.AUTH_PROXY.egress(),
                litellm.SERVICE.egress(),
                # hostNetwork: Cilium sees the node, not an endpoint.
                EgressRule.to_entities(Entity.REMOTE_NODE, Entity.HOST, ports=[home_assistant.SERVICE.port.number]),
                # Local Gateway requests also need backend identity/target-port grants: keep those
                # with the public-origin egress PolicySets in egress_staging_credentials.py (#9495).
                *cilium.open_internet_egress(ports=[443, 80]),
            ],
        )
