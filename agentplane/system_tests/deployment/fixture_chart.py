"""Compose the ephemeral k3s Agentplane stack directly from cdk8s constructs.

The fixture keeps the service contracts and settings authored in cluster/cdk8s/agentplane.
It supplies bare-k3s dependencies (Secrets, local-path storage) as inputs
and never reads or edits the production generated manifest.

Browsers and services reach the app by its in-cluster Service name: Pods through the cluster DNS,
the test process on the node through `/etc/hosts` (`stack.py`).
"""

from __future__ import annotations

from collections.abc import Sequence
from dataclasses import dataclass, replace
from typing import Any

from agentplane_m_policyset_crds.works.allegedly.m.agentplane import PolicySet, PolicySetSpec, PolicySetSpecForProvider
from cdk8s import ApiObjectMetadata, App, Chart, Size
from cdk8s_plus_34 import (
    ConfigMap,
    ContainerResources,
    Cpu,
    CpuResources,
    Deployment,
    DeploymentStrategy,
    EnvValue,
    ImagePullPolicy,
    MemoryResources,
    PodSecurityContextProps,
    ServiceAccount,
    k8s,
)
from cert_manager_clusterissuer_crds.io.cert_manager import (
    ClusterIssuer,
    ClusterIssuerSpec,
    ClusterIssuerSpecCa,
    ClusterIssuerSpecSelfSigned,
)
from cert_manager_crds.io.cert_manager import (
    Certificate,
    CertificateSpec,
    CertificateSpecIssuerRef,
    CertificateSpecPrivateKeyRotationPolicy,
    CertificateSpecUsages,
)
from constructs import Construct
from google.protobuf import duration_pb2
from kubevirt_virtualmachine_crds.io.kubevirt import (
    VirtualMachineSpecTemplateSpecDomainFirmware,
    VirtualMachineSpecTemplateSpecDomainFirmwareKernelBoot,
    VirtualMachineSpecTemplateSpecDomainFirmwareKernelBootContainer,
)
from pydantic import AnyHttpUrl
from trust_manager_crds.io.cert_manager.trust import (
    Bundle,
    BundleSpec,
    BundleSpecSources,
    BundleSpecSourcesSecret,
    BundleSpecTarget,
    BundleSpecTargetConfigMap,
    BundleSpecTargetNamespaceSelector,
)

# Aliased: several packages name their schema module `config_pb2`.
from agentplane.action_service import config_pb2 as action_config
from agentplane.action_service.api import execution_profile_mode_pb2
from agentplane.app import config_pb2 as app_config, public_config_pb2
from agentplane.code_mode import cell_pb2, supervisor_limits_pb2
from agentplane.controlplane.environments.runtimeconfig import catalog_pb2
from agentplane.env import config_pb2 as env_config
from agentplane.env.execution_limits import (
    STANDARD_MAX_OPEN_CONNECTIONS,
    STANDARD_MAX_OUTSTANDING_CALLS_PER_CONNECTION,
    standard_execution_limits,
    standard_executor_health,
    standard_executor_shutdown,
)
from agentplane.identity.operator import config_pb2 as operator_config_pb2  # collides with this module's config_pb2
from agentplane.llm_ingress import config_pb2 as llm_ingress_config
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    EGRESS_PROXY_URI,
    ENVIRONMENT_CONTROLLER_URI,
    GITHUB_OBSERVER_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    SESSIONS_URI,
)
from agentplane.policy import config_pb2

# gazelle:include_dep @pypi//protobuf
from agentplane.proto import backoff_pb2, session_pb2
from agentplane.proto.database_pool_pb2 import DatabasePool

# Aliased: the Policy Controller schema module is also `config_pb2`.
from agentplane.sampler import config_pb2 as sampler_config
from agentplane.sampler.supervisor import config_pb2 as supervisor_config
from agentplane.system_tests.deployment import dex, fixture_database, launch_preset, runtime_grant
from agentplane.system_tests.deployment.local_models import LOCAL_MODEL_MODELS
from agentplane.system_tests.deployment.rendered_fixture import (
    BrowserService,
    EnvironmentRuntime,
    LocalModel,
    Models,
    OperatorTokenIssuer,
    PublicLiteLLM,
)
from agentplane.system_tests.driver.action_cli import CALLER_PROFILE
from agentplane.system_tests.driver.native_auth import (
    NATIVE_CLIENT_NAME,
    RUNTIME_PROXY_TEST_READER_CERTIFICATE,
    RUNTIME_PROXY_TEST_READER_SECRET,
    RUNTIME_PROXY_TEST_READER_URI,
)
from agentplane.system_tests.k3s.namespaces import CREDENTIALS_NAMESPACE, NAMESPACE
from agentplane.system_tests.vm import configuration as vm_configuration, guest_root
from cluster.cdk8s import public_web_pki
from cluster.cdk8s.agentplane import (
    actions,
    app as app_component,
    app_settings,
    central_sampler,
    central_sampler_workload,
    control_plane_workload,
    docs,
    egress,
    environment_controller,
    environment_guest,
    environment_pod,
    environment_vm,
    exposed_services,
    github_observer,
    history_service,
    launcher_relay,
    llm_ingress,
    mcp_edge,
    policy_controller,
    policy_controller_rbac,
    runtime_gateway,
    session_dispatcher,
    workload_certificate_admission,
    workload_pod,
    workload_tls,
)
from cluster.cdk8s.agentplane.chart import RUNNER_TRUST_BUNDLE, RUNNER_TRUST_BUNDLE_KEY, Namespace
from cluster.cdk8s.agentplane.egress_credentials import EgressCredentials
from cluster.cdk8s.agentplane.environment import (
    ActionsProps,
    AppProps,
    CentralSamplerProps,
    EgressProps,
    Environment,
    ExposedServiceKey,
    LlmIngressProps,
    McpEdgeProps,
    ReplicaProfile,
    ServiceActionGroupProps,
)
from cluster.cdk8s.agentplane.kubernetes_accounts import KubernetesAccounts
from cluster.cdk8s.agentplane.model_selections import HarnessRoutes
from cluster.cdk8s.agentplane.namespaces import kubernetes_accounts_namespace
from cluster.cdk8s.agentplane.service_database import Database
from cluster.cdk8s.agentplane.subjects import ServiceAccountRef
from cluster.cdk8s.cert_manager.cluster_ca import add_workload_ca
from cluster.cdk8s.kubevirt.virtual_machine import HostDiskRoot
from cluster.cdk8s.providers.agentplane.policy_set import Rule
from cluster.cdk8s.providers.cert_manager.certificate import CertificatePrivateKey
from cluster.cdk8s.service_ref import Pods, ServiceRef
from model_catalog.catalog import GPT6_LUNA_RESPONSES, HAIKU_5_5_API, Route


@dataclass(frozen=True)
class AppFixture:
    """The integration App and the fixture access facts it exposes to system-test setup."""

    construct: Construct
    service: ServiceRef
    origin: str
    operator_tokens: OperatorTokenIssuer

    @property
    def browser_service(self) -> BrowserService:
        return BrowserService(name=self.service.name, host=self.service.host, fqdn=self.service.fqdn)


NATIVE_TEST_CLIENT = NATIVE_CLIENT_NAME
_NATIVE_TEST_CLIENT_LABELS = {"app.kubernetes.io/name": NATIVE_TEST_CLIENT}
# Runner environments use this image; the idle identity Pod reuses PostgreSQL instead.
ENVIRONMENT_TOOLS_IMAGE = "registry-gitlab.allegedly.works/agentydragon/ducktape/environment-tools"
# The native identity Pod reuses the already imported fixture PostgreSQL image; OCI inspection of
# its pinned linux/amd64 manifest confirms /bin -> usr/bin and executable usr/bin/sleep.
NATIVE_TEST_CLIENT_IMAGE = fixture_database.IMAGE
APP_SERVICE = app_component.service(NAMESPACE)
APP_ORIGIN = APP_SERVICE.url
ACTIONS_SERVICE = actions.service(NAMESPACE)
MCP_EDGE_SERVICE = mcp_edge.tls_service(NAMESPACE)
APP_CLIENT_ID = "test-app-login"
APP_CLIENT_SECRET = "test-k3s-app-client-secret"
_MCP_LINKAGE_CLIENT_ID = "test-mcp-linkage"
# The app's OIDC issuer is this test-only one, whose key the stack pins.
OPERATOR_TOKENS = OperatorTokenIssuer(
    issuer="https://test-operator-issuer.test",
    audience=APP_CLIENT_ID,
    subject="test-operator-subject",
    username="test-operator",
)
_VM_GUEST_BOOT_IMAGE = "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-vm-guest-boot:unset"
_VM_GUEST_ROOT_IMAGE = "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-vm-guest-root:unset"
# The serial guest/initramfs_init mounts as the root.
_VM_GUEST_ROOT_SERIAL = "guest-root"
_VM_CODEX_READINESS = env_config.CodexReadiness(
    executor_dependency_timeout=duration_pb2.Duration(seconds=120),
    app_server_start_timeout=duration_pb2.Duration(seconds=90),
    app_server_initialize_timeout=duration_pb2.Duration(seconds=60),
)
_VM_EXECUTOR_READINESS = env_config.ExecutorReadiness(
    ready_timeout=duration_pb2.Duration(seconds=60),
    probe_timeout=duration_pb2.Duration(seconds=5),
    probe_interval=duration_pb2.Duration(nanos=100_000_000),
)
_VM_GUEST_KERNEL_ARGS = "console=ttyS0 net.ifnames=0"
# What the app offers when LLM ingress forwards to the scenario's scripted model. Scenarios take each harness's
# first model; a ChatGPT route puts Codex in code mode.
LOCAL_MODEL_ROUTES = HarnessRoutes(
    claude=(LOCAL_MODEL_MODELS[session_pb2.HARNESS_CLAUDE],), codex=(LOCAL_MODEL_MODELS[session_pb2.HARNESS_CODEX],)
)
LOCAL_MODEL_ROUTES_WITH_SAMPLER = replace(LOCAL_MODEL_ROUTES, central_sampler=(GPT6_LUNA_RESPONSES,))
# What the app offers when LLM ingress forwards to the public LiteLLM: models the BuildBuddy live-test key's
# lane admits (`cheap_experiments_models`), neither waiting on the shared GPU.
PUBLIC_LITELLM_ROUTES = HarnessRoutes(claude=(HAIKU_5_5_API,), codex=(GPT6_LUNA_RESPONSES,))
_ONE_REPLICA = ReplicaProfile(count=1, strategy=DeploymentStrategy.recreate(), min_ready=None, pdb_min_available=None)
_EGRESS_CA = "systest-egress-ca"
_LITELLM_KEY_SECRET = "litellm-key-cheap-experiments"
_SESSION_PRESETS = {launch_preset.SESSION_PRESET: launch_preset.session_preset(model=GPT6_LUNA_RESPONSES.id)}
_ENVIRONMENT_PRESETS = [launch_preset.environment_preset(policy_sets=["test-packages"])]


def add_secret(
    chart: Chart, name: str, data: dict[str, str], *, namespace: str = NAMESPACE, kind: str = "Opaque"
) -> k8s.KubeSecret:
    return k8s.KubeSecret(
        chart,
        f"fixture-secret-{namespace}-{name}",
        metadata=k8s.ObjectMeta(name=name, namespace=namespace),
        type=kind,
        string_data=data,
    )


APP_CALLERS = {ServiceAccountRef(namespace=NAMESPACE, name=app_component.NAME): APP_SERVICE.pods}
NATIVE_CALLERS = {
    ServiceAccountRef(namespace=NAMESPACE, name=NATIVE_TEST_CLIENT): Pods(
        namespace=NAMESPACE, labels=tuple(_NATIVE_TEST_CLIENT_LABELS.items())
    )
}
BACKEND_DATABASES = (
    Database.ACTIONS,
    Database.EGRESS,
    Database.GITHUB_OBSERVER,
    Database.HISTORY,
    Database.SESSION_DISPATCHER,
    Database.POLICY,
)


def operator_oidc() -> operator_config_pb2.OperatorOidc:
    return dex.operator_oidc(app_client_id=APP_CLIENT_ID)


def runtime_catalog(routes: HarnessRoutes) -> catalog_pb2.Catalog:
    """Publish the recipe's actual route selections."""
    catalog = app_settings.runtime_catalog(routes, central_sampler_enabled=bool(routes.central_sampler))
    if routes.central_sampler:
        # This fixture exercises the pinned Lite host with its official model.
        assert list(catalog.models.harnesses[session_pb2.Harness.Name(session_pb2.HARNESS_CENTRAL_SAMPLER)]) == [
            GPT6_LUNA_RESPONSES.id
        ]
    return catalog


def app_props(
    *, routes: HarnessRoutes, operator_oidc: operator_config_pb2.OperatorOidc, operator_token_key: str, app_origin: str
) -> AppProps:
    catalog = app_settings.model_catalog(routes, central_sampler_enabled=bool(routes.central_sampler))
    config = app_config.Settings(
        database_pool=DatabasePool(max_open=16, max_idle=8),
        models=catalog.config(),
        connection_service_url=str(AnyHttpUrl(f"https://{MCP_EDGE_SERVICE.authority}")),
        session_presets=_SESSION_PRESETS,
        environment_preset_list=_ENVIRONMENT_PRESETS,
        new_environment_defaults=public_config_pb2.NewEnvironmentDefaults(wake_on_send=False),
        egress_admin_url=str(AnyHttpUrl(egress.admin(NAMESPACE).url)),
        egress_admin_tls=workload_tls.service_client_tls(EGRESS_PROXY_URI, client_uri=APP_URI),
        kubevirt_console_namespace=NAMESPACE,
        session_dispatcher_target=session_dispatcher.sessions_service(NAMESPACE).authority,
        session_dispatcher_tls=workload_tls.service_client_tls(SESSION_DISPATCHER_URI, client_uri=APP_URI),
        environment_service=app_config.EnvironmentServicePeer(
            target=session_dispatcher.sessions_service(NAMESPACE).authority,
            request_timeout=duration_pb2.Duration(seconds=20),
            tls=workload_tls.service_client_tls(SESSION_DISPATCHER_URI, client_uri=APP_URI),
        ),
        policy_service_target=policy_controller.tls_service(NAMESPACE).authority,
        policy_service_tls=workload_tls.service_client_tls(POLICY_CONTROLLER_URI, client_uri=APP_URI),
        history_service_target=history_service.service(NAMESPACE).authority,
        history_service_tls=workload_tls.service_client_tls(HISTORY_SERVICE_URI, client_uri=APP_URI),
        listen_address="0.0.0.0:8080",
        oidc=app_settings.oidc(
            issuer=OPERATOR_TOKENS.issuer, public_base_url=app_origin, static_ed25519_keys=[operator_token_key]
        ),
        action_federation=dex.action_federation(operator_oidc),
        frontend_config=public_config_pb2.FrontendConfig(
            trace_search=public_config_pb2.TraceSearch(
                grafana_base_url="https://grafana.example.test/",
                tempo_datasource_uid="fixture-tempo",
                deployment_environment="system-test",
            ),
            langfuse_search=app_settings.langfuse_search(
                base_url=AnyHttpUrl("https://langfuse.example.test/"),
                project_id="fixture-project",
                identity_key="fixture_identity",
                identity_uid_key="fixture_identity_uid",
            ),
        ),
    )
    app_settings.write_service_timeouts(config)
    return AppProps(
        origin=app_origin, oidc_issuer=OPERATOR_TOKENS.issuer, reach_incluster_authentik=False, config=config
    )


def central_sampler_props(models: Sequence[Route]) -> CentralSamplerProps:
    duration = duration_pb2.Duration
    cell = cell_pb2.CellLimits(
        heap_bytes=16 << 20,
        external_bytes=1 << 20,
        unread_output_bytes=1 << 20,
        run_time=duration(seconds=120),
        store_value_bytes=64 << 10,
        store_session_keys=64,
        store_session_bytes=1 << 20,
        call_result_bytes=1 << 20,
    )
    return CentralSamplerProps(
        setup_executor_retry=backoff_pb2.ExponentialBackoff(
            initial=duration(seconds=1), max=duration(seconds=1), max_attempts=0
        ),
        code_mode_cell_limits=cell,
        code_mode_pool_reader=sampler_config.CodeModePoolReaderLimits(recovery_batch=8, max_event_window=16),
        code_mode_pool_calls=sampler_config.CodeModePoolCallLimits(
            max_in_flight=4, rescan_interval=duration(nanos=100_000_000)
        ),
        code_mode_supervisor=supervisor_config.Settings(
            worker_path="/usr/local/bin/code_mode_worker",
            health_listen=f"0.0.0.0:{central_sampler.SUPERVISOR_HEALTH_PORT}",
            database_pool=DatabasePool(max_open=8, max_idle=2),
            startup_timeout=duration(seconds=30),
            limits=supervisor_limits_pb2.SupervisorLimits(
                max_live_cells=4,
                max_live_cells_per_session=4,
                claim_scan_sessions=4,
                cell_max_heap_bytes=cell.heap_bytes,
                cell_max_external_bytes=cell.external_bytes,
                cell_max_unread_output_bytes=cell.unread_output_bytes,
                cell_max_run_time=cell.run_time,
                max_event_bytes=1 << 20,
                max_output_batch_bytes=1 << 20,
                cell_lease_duration=duration(seconds=30),
                cell_renew_interval=duration(seconds=4),
                rescan_interval=duration(nanos=100_000_000),
                db_operation_timeout=duration(seconds=5),
                output_flush_interval=duration(nanos=10_000_000),
                worker_start_timeout=duration(seconds=10),
                drain_grace=duration(seconds=5),
                cancel_budget=duration(seconds=3),
                worker_reap_timeout=duration(seconds=2),
                max_worker_message_bytes=5 << 20,
                max_worker_pending_requests=8,
                max_timers=8,
                max_worker_log_bytes=4 << 10,
            ),
        ),
        actions=sampler_config.Actions(
            target=ACTIONS_SERVICE.authority,
            tls=peertls_config_pb2.TLS(
                cert_file="/run/agentplane/workload-tls/tls.crt",
                key_file="/run/agentplane/workload-tls/tls.key",
                ca_file=workload_tls.TRUST_BUNDLE_FILE,
            ),
        ),
        models={
            model.id: sampler_config.Model(
                connection="llm-ingress",
                provider_model=model.id,
                response_header_timeout=duration_pb2.Duration(seconds=360),
                reasoning_efforts=sorted({"", *model.reasoning_efforts}),
                api="responses",
                responses=sampler_config.Responses(api_dialect=sampler_config.RESPONSES_DIALECT_LITE),
                exec_tool_encoding=sampler_config.EXEC_ENCODING_FREEFORM,
            )
            for model in models
        },
        connections={
            "llm-ingress": sampler_config.Connection(
                base_url=f"https://{llm_ingress.service(NAMESPACE).authority}",
                auth=sampler_config.Auth(agentplane_ingress=sampler_config.AgentplaneIngressAuth()),
                tls=workload_tls.service_client_tls(LLM_INGRESS_URI, client_uri=CENTRAL_SAMPLER_URI),
            )
        },
        max_live_sessions=2,
        tool_budgets=sampler_config.ToolBudgets(
            foreground_yield_ms=30_000,
            background_yield_ms=300_000,
            view_image_bytes=32 << 20,
            prompt_image_input_bytes=1 << 30,
            code_mode_default_output_tokens=10_000,
        ),
        # Gateway reconnect has a bounded 120s window; a live turn must outlast it.
        rpc_timeout=duration_pb2.Duration(seconds=10),
        database_operation_timeout=duration_pb2.Duration(seconds=10),
        executor_initialize_timeout=duration_pb2.Duration(seconds=30),
        # Roll and crash cases wait out a dead owner's lease. Renewal every ~8 s, bounded by
        # rpc_timeout, finishes by ~18 s.
        lease=duration_pb2.Duration(seconds=25),
    )


_HISTORY_WAIT = ServiceActionGroupProps(caller_profile_id=CALLER_PROFILE)


def actions_props(
    *,
    operator_oidc: operator_config_pb2.OperatorOidc | None,
    oauth_secret_items: Sequence[str],
    central_sampler_session_delegation: bool,
) -> ActionsProps:
    return ActionsProps(
        central_sampler_session_delegation=central_sampler_session_delegation,
        operator_oidc=operator_oidc,
        caller_service_account_namespaces=frozenset({NAMESPACE}),
        mcp_servers={},
        action_groups={},
        execution_profiles={
            CALLER_PROFILE: action_config.ExecutionProfile(
                execution_mode=execution_profile_mode_pb2.EXECUTION_PROFILE_MODE_CALLER_IDENTITY,
                description="Fixture caller profile: the submitting Identity.",
                allow_named_identity=True,
            )
        },
        oauth_secret_items=oauth_secret_items,
        exposed_services=frozenset(
            {
                # One Identity drives a Session of another through these groups.
                ExposedServiceKey.SESSIONS,
                ExposedServiceKey.HISTORY,
                ExposedServiceKey.DOCS,
                ExposedServiceKey.ENVIRONMENTS,
                # It reads its grant's PolicySet, and PolicyService refuses it a grant.
                ExposedServiceKey.POLICY,
                # An Identity reads its own egress rules and decisions through these.
                ExposedServiceKey.EGRESS_RULES,
                ExposedServiceKey.EGRESS_ADMIN,
            }
        ),
        exposed_caller_profile_id=CALLER_PROFILE,
        history_wait=_HISTORY_WAIT,
    )


def mcp_edge_props(*, operator_oidc: operator_config_pb2.OperatorOidc, oauth_secret_name: str | None) -> McpEdgeProps:
    return McpEdgeProps(operator_oidc=operator_oidc, oauth_secret_name=oauth_secret_name, hostname=None)


# The Runtime's Session and command deadlines.
_RUNTIME_DEADLINES = env_config.RuntimeDeadlines(
    session_startup=duration_pb2.Duration(seconds=90),
    command_startup=duration_pb2.Duration(seconds=30),
    command_message=duration_pb2.Duration(seconds=5),
    command_fence=duration_pb2.Duration(seconds=90),
    session_watch_write_timeout=duration_pb2.Duration(seconds=10),
)
_EXECUTOR_TRANSPORT = env_config.ExecutorTransport(native_send_timeout=duration_pb2.Duration(seconds=10))


def environment(
    *,
    runtime: EnvironmentRuntime,
    routes: HarnessRoutes,
    app: AppProps | None,
    central_sampler: CentralSamplerProps | None,
    actions: ActionsProps,
    mcp_edge: McpEdgeProps,
) -> Environment:
    """Build one frozen fixture Environment from explicit component props and route selections."""
    return Environment(
        namespace=NAMESPACE,
        description="Agentplane k3s fixture",
        native_session_handoff=True,
        replicas=_ONE_REPLICA,
        # These scenarios check delivery and acknowledgement; worker integration tests cover
        # debounce deadlines. Keep batching enabled without a minute-long wait per notice.
        runtime_catalog=runtime_catalog(routes),
        settle_deltas=True,
        history_commit_entry_limit=128,
        history_commit_byte_limit=1 << 20,
        history_frame_queue_limit=16,
        central_sampler=central_sampler,
        llm_ingress=LlmIngressProps(
            litellm_key_secret_name=_LITELLM_KEY_SECRET,
            models=[],
            codex_routes=routes.codex,
            route_grant_mode=llm_ingress_config.ROUTE_GRANT_MODE_OBSERVE,
        ),
        egress=EgressProps(
            ca_secret_name=_EGRESS_CA,
            credentials_namespace=CREDENTIALS_NAMESPACE,
            replicas=_ONE_REPLICA,
            traffic_distribution=None,
        ),
        app=app,
        actions=actions,
        mcp_edge=mcp_edge,
        vm_environments=runtime is EnvironmentRuntime.KUBEVIRT,
        runtime_deadlines=_RUNTIME_DEADLINES,
        pod_executor_transport=_EXECUTOR_TRANSPORT,
        pod_execution_limits=standard_execution_limits(),
        vm_resources=vm_configuration.RESOURCES if runtime is not EnvironmentRuntime.POD else None,
        vm_executor=env_config.Executor(
            limits=standard_execution_limits(),
            readiness=_VM_EXECUTOR_READINESS,
            health=standard_executor_health(),
            shutdown=standard_executor_shutdown(),
            max_open_connections=STANDARD_MAX_OPEN_CONNECTIONS,
            max_outstanding_calls_per_connection=STANDARD_MAX_OUTSTANDING_CALLS_PER_CONNECTION,
            transport=_EXECUTOR_TRANSPORT,
            shell=env_config.ExecutorShell(name="bash", path="/run/current-system/sw/bin/bash"),
            url="ws://127.0.0.1:4501",
            owner=env_config.ExecutorOwner(systemd=env_config.ExecutorOwner.Systemd()),
            placement="systemd",
        )
        if runtime is not EnvironmentRuntime.POD
        else None,
        vm_console_autologin=True,
        # Idle-suspend scenarios wait out the idle duration they set.
        minimum_idle_suspend_after=duration_pb2.Duration(seconds=10),
    )


def _add_runner_root(chart: Chart) -> None:
    bootstrap = ClusterIssuer(
        chart,
        "runner-root-bootstrap",
        metadata=ApiObjectMetadata(name="test-runner-root-bootstrap"),
        spec=ClusterIssuerSpec(self_signed=ClusterIssuerSpecSelfSigned()),
    )
    root_secret = "test-runner-root"
    Certificate(
        chart,
        "runner-root",
        metadata=ApiObjectMetadata(name="test-runner-root", namespace="cert-manager"),
        spec=CertificateSpec(
            secret_name=root_secret,
            common_name="test-k3s-runner-root",
            is_ca=True,
            duration="87600h",
            renew_before="8760h",
            # Already-issued intermediates must survive a root reissuance during fixture startup.
            # Cleanup removes the root Secret between fixtures, so each fixture still gets a fresh key.
            private_key=CertificatePrivateKey.ecdsa_p256(CertificateSpecPrivateKeyRotationPolicy.NEVER),
            usages=[CertificateSpecUsages.CERT_SIGN, CertificateSpecUsages.CRL_SIGN],
            issuer_ref=CertificateSpecIssuerRef(name=bootstrap.name, kind="ClusterIssuer"),
        ),
    )
    ClusterIssuer(
        chart,
        "runner-internal-issuer",
        # add_workload_ca signs from the production issuer reference.
        metadata=ApiObjectMetadata(name="cluster-internal-ca"),
        spec=ClusterIssuerSpec(ca=ClusterIssuerSpecCa(secret_name=root_secret)),
    )
    Bundle(
        chart,
        "environment-runtime-trust",
        metadata=ApiObjectMetadata(name=RUNNER_TRUST_BUNDLE),
        spec=BundleSpec(
            sources=[BundleSpecSources(secret=BundleSpecSourcesSecret(name=root_secret, key="ca.crt"))],
            target=BundleSpecTarget(
                config_map=BundleSpecTargetConfigMap(key=RUNNER_TRUST_BUNDLE_KEY),
                namespace_selector=BundleSpecTargetNamespaceSelector(
                    match_labels={"kubernetes.io/metadata.name": NAMESPACE}
                ),
            ),
        ),
    )


def add_native_test_client(chart: Chart, env: Environment) -> None:
    """Give backend-only clients the App role SVID and a legacy History reader account."""
    account = ServiceAccount(
        chart,
        "native-test-client-account",
        metadata=ApiObjectMetadata(name=NATIVE_TEST_CLIENT, namespace=NAMESPACE),
        automount_token=False,
    )
    deployment = Deployment(
        chart,
        "native-test-client-deployment",
        metadata=ApiObjectMetadata(name=NATIVE_TEST_CLIENT, namespace=NAMESPACE, labels=_NATIVE_TEST_CLIENT_LABELS),
        pod_metadata=ApiObjectMetadata(labels=_NATIVE_TEST_CLIENT_LABELS),
        replicas=1,
        strategy=DeploymentStrategy.recreate(),
        service_account=account,
        automount_service_account_token=False,
        security_context=PodSecurityContextProps(ensure_non_root=True, user=1000, group=1000),
    )
    container = deployment.add_container(
        name="native-test-client",
        image=NATIVE_TEST_CLIENT_IMAGE,
        image_pull_policy=ImagePullPolicy.IF_NOT_PRESENT,
        # A bare sleep as PID 1 ignores SIGTERM and consumes the full Pod grace period.
        command=["/bin/sh", "-c", "trap 'exit 0' TERM; sleep infinity & wait"],
        resources=ContainerResources(
            cpu=CpuResources(request=Cpu.millis(10)), memory=MemoryResources(request=Size.mebibytes(16))
        ),
    )

    workload_tls.service_certificate(deployment, env, container=container, name=app_component.NAME, uri=APP_URI)


def configure_port_forward_tls(documents: list[dict[str, Any]]) -> None:
    """Give port-forwarded Python gRPC clients DNS SANs to verify in the k3s-only fixture."""
    names_by_certificate = {
        "agentplane-egress-proxy": f"egress-admin.{NAMESPACE}.svc.cluster.local",
        "runtime-gateway-workload": runtime_gateway.service(NAMESPACE).fqdn,
        "controlplane-workload": session_dispatcher.sessions_service(NAMESPACE).fqdn,
        "policy-controller-workload": policy_controller.tls_service(NAMESPACE).fqdn,
    }
    certificates = {
        document["metadata"]["name"]: document["spec"]
        for document in documents
        if document.get("kind") == "Certificate"
    }
    for certificate_name, dns_name in names_by_certificate.items():
        certificates[certificate_name]["dnsNames"] = [dns_name]
    if history := certificates.get("history-service-workload"):
        history["dnsNames"] = [f"history-service.{NAMESPACE}.svc.cluster.local"]
    certificates["controlplane-workload"]["ipAddresses"] = ["127.0.0.1"]
    if sampler := certificates.get("central-sampler-workload"):
        sampler["dnsNames"] = [f"central-sampler.{NAMESPACE}.svc.cluster.local"]


def new_chart(env: Environment) -> Chart:
    chart = Chart(App(), "agentplane", disable_resource_name_hashes=True)
    Namespace(chart, "namespace", env)
    return chart


def add_fixture_pki(
    chart: Chart, env: Environment, *, ca_cert: str, ca_key: str, system_roots: str, cluster_ca: str
) -> None:
    _add_runner_root(chart)
    add_workload_ca(chart)
    workload_tls.certificate(
        chart,
        "runtime-proxy-test-reader-certificate",
        env,
        name=RUNTIME_PROXY_TEST_READER_CERTIFICATE,
        secret_name=RUNTIME_PROXY_TEST_READER_SECRET,
        uri=RUNTIME_PROXY_TEST_READER_URI,
    )
    workload_certificate_admission.add_workload_certificate_admission(
        chart,
        workload_credential_issuers={ServiceAccountRef(namespace=NAMESPACE, name=policy_controller.NAME)},
        # The user k3s writes its admin kubeconfig for, which applies these manifests.
        service_requester="system:admin",
        cert_manager=ServiceAccountRef(namespace="cert-manager", name="cert-manager"),
    )
    add_secret(chart, _EGRESS_CA, {"tls.crt": ca_cert, "tls.key": ca_key, "ca.crt": ca_cert}, kind="kubernetes.io/tls")
    Bundle(
        chart,
        "fixture-egress-trust",
        metadata=ApiObjectMetadata(name=_EGRESS_CA),
        # The fixture's SVID root is independent of its Kubernetes API CA.
        spec=BundleSpec(
            sources=[
                BundleSpecSources(in_line=system_roots + ca_cert + cluster_ca),
                BundleSpecSources(secret=BundleSpecSourcesSecret(name="test-runner-root", key="ca.crt")),
            ],
            target=BundleSpecTarget(
                config_map=BundleSpecTargetConfigMap(key="ca-certificates.crt"),
                namespace_selector=BundleSpecTargetNamespaceSelector(
                    match_labels={"kubernetes.io/metadata.name": NAMESPACE}
                ),
            ),
        ),
    )
    ConfigMap(
        chart,
        "fixture-public-web-pki",
        metadata=ApiObjectMetadata(name=public_web_pki.NAME, namespace=NAMESPACE),
        data={public_web_pki.KEY: system_roots},
    )
    ConfigMap(
        chart,
        "fixture-egress-upstream-ca",
        metadata=ApiObjectMetadata(name="systest-egress-upstream-ca", namespace=NAMESPACE),
        data={"ca-certificates.crt": system_roots + cluster_ca},
    )


def add_backend_services(
    chart: Chart,
    env: Environment,
    *,
    models: Models,
    platform_callers: dict[ServiceAccountRef, Pods],
    include_history: bool,
    include_observer: bool,
) -> Construct:
    # Control-plane `memory_request`s below are the measured peak working set (`memory/peaks.json`
    # in a suite's undeclared outputs) plus about half again, so the node keeps room for Environments.
    llm_ingress.LlmIngress(
        chart,
        "llm-ingress",
        env,
        litellm_url=_litellm_url(models),
        placement=None,
        registry_secret_name=None,
        memory_request=Size.mebibytes(32),
        memory_limit=None,
    )
    database_env = {"PGSSLMODE": EnvValue.from_value("disable")}
    session_receivers = (
        [history_service.service(env.namespace), llm_ingress.service(env.namespace)]
        if include_history
        else [llm_ingress.service(env.namespace)]
    )
    docs.Docs(chart, "docs", env, placement=None, registry_secret_name=None)
    egress.Egress(
        chart,
        "egress",
        env,
        database_url=Database.EGRESS.url(chart, namespace=env.namespace),
        runners=environment_pod.pods(env.namespace),
        litellm_host="litellm.allegedly.works" if isinstance(models, PublicLiteLLM) else None,
        litellm_cluster_internal=not isinstance(models, PublicLiteLLM),
        placement=None,
        registry_secret_name=None,
        container_env=database_env,
        memory_request=Size.mebibytes(32),
        memory_limit=None,
        tls_passthrough_services=[
            *session_receivers,
            session_dispatcher.sessions_service(env.namespace),
            actions.service(NAMESPACE),
            docs.tls_service(env.namespace),
            docs.grpc_service(env.namespace),
            policy_controller.tls_service(env.namespace),
        ],
    )
    # The isolated integration environment does not load staging's baseline PolicySet.
    for policy, grants in (
        ("test-self-sessions", [Rule.create_sessions_as_self(), Rule.bind_sessions_in_own_environments()]),
        ("test-packages", egress.PUBLIC_PACKAGE_GRANTS),
        ("test-github-clone", egress.PUBLIC_GITHUB_CLONE_GRANTS),
    ):
        PolicySet(
            chart,
            f"policy-set-{policy}",
            metadata=ApiObjectMetadata(name=policy, namespace=env.namespace),
            spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(grants=grants)),
        )
    observer_caller = (
        {ServiceAccountRef(namespace=NAMESPACE, name=github_observer.NAME): github_observer.service(NAMESPACE).pods}
        if include_observer
        else {}
    )
    actions_actor = ServiceAccountRef(namespace=env.namespace, name=actions.NAME)
    gateway_callers = platform_callers | observer_caller
    sessions_url = Database.SESSION_DISPATCHER.url(chart, namespace=env.namespace)
    control_plane_workload.add_service(chart, env)
    control_plane_workload.ControlPlane(
        chart,
        "controlplane",
        env,
        dispatcher_callers=gateway_callers | actions.subscription_callers(env),
        delegation_actor=actions_actor if actions.session_dispatcher_delegation_enabled(env) else None,
        database_url=sessions_url,
        # Closing a detached Session leaves its Identity claim until the next sync. Use the
        # shortest interval that preserves the five-second RPC budget during fixture cleanup.
        session_claim_sync_interval=duration_pb2.Duration(seconds=5),
        runtime_proxy_readers=(RUNTIME_PROXY_TEST_READER_URI,),
        sessions_image="registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-control-plane:unset",
        registry_secret_name=None,
        placement=None,
        container_env=database_env,
        memory_request=Size.mebibytes(64),
        memory_limit=None,
    )
    if include_history:
        history_service.HistoryService(
            chart,
            "history-service",
            env,
            database_url=Database.HISTORY.url(chart, namespace=env.namespace),
            callers=platform_callers | observer_caller | actions.history_service_callers(env),
            delegation_actor=actions_actor if actions.history_service_delegation_enabled(env) else None,
            placement=None,
            registry_secret_name=None,
            container_env=database_env,
            memory_request=Size.mebibytes(48),
            memory_limit=None,
        )
    environment_controller.ControllerResources(chart, "environments", env, crossplane_provider_agentplane=None)
    runtime_gateway.RuntimeGateway(chart, "runtime-gateway", env, placement=None, registry_secret_name=None)
    action_service = actions.Actions(
        chart,
        "actions",
        env,
        database_url=Database.ACTIONS.url(chart, namespace=env.namespace),
        history=history_service.service(NAMESPACE),
        dispatcher=session_dispatcher.sessions_service(NAMESPACE),
        egress=egress.admin(NAMESPACE),
        service_action_groups=exposed_services.service_action_groups(env),
        grpc_endpoints=exposed_services.grpc_endpoints(env),
        connect_github_observer=include_observer,
        placement=None,
        registry_secret_name=None,
        image_pull_policy=ImagePullPolicy.IF_NOT_PRESENT,
        memory_request=Size.mebibytes(32),
        memory_limit=None,
    )
    if include_observer:
        github_observer.GitHubObserver(
            chart,
            "github-observer",
            env,
            database_url=Database.GITHUB_OBSERVER.url(chart, namespace=env.namespace),
            dispatcher=session_dispatcher.sessions_service(NAMESPACE),
            placement=None,
            registry_secret_name=None,
            container_env=database_env,
            memory_request=Size.mebibytes(32),
            memory_limit=None,
        )
    return action_service


def add_central_sampler(chart: Chart, env: Environment) -> Construct:
    return central_sampler_workload.CentralSampler(
        chart,
        "central-sampler",
        env,
        tool_peers=exposed_services.configure_tools(chart, env),
        database_url=Database.CENTRAL_SAMPLER.url(chart, namespace=env.namespace),
        code_mode_supervisor_login=True,
        placement=None,
        registry_secret_name=None,
    )


def add_app(chart: Chart, env: Environment) -> AppFixture:
    if env.app is None:
        raise ValueError("the fixture App requires app configuration")
    service = app_component.App(
        chart,
        "app",
        env,
        database_url=Database.APP.url(chart, namespace=env.namespace, key="async-uri"),
        placement=None,
        registry_secret_name=None,
        memory_request=Size.mebibytes(48),
        memory_limit=None,
    )
    # The app and the Actions MCP client read their normal Secret names.
    add_secret(
        chart,
        app_component.oidc_secret(NAMESPACE).name,
        {
            "client-id": APP_CLIENT_ID,
            "client-secret": APP_CLIENT_SECRET,
            "session-secret": "test-k3s-app-session-secret",
        },
    )
    add_secret(
        chart,
        actions.mcp_oauth_secret(NAMESPACE).name,
        {"client-id": _MCP_LINKAGE_CLIENT_ID, "client-secret": "test-k3s-actions-client-secret"},
    )
    # Keep this policy probe off service-owned SVID routes, whose receivers authorize their
    # requests after opaque CONNECT. The app origin is an ordinary intercepted destination.
    PolicySet(
        chart,
        f"policy-set-{runtime_grant.POLICY_SET}",
        metadata=ApiObjectMetadata(name=runtime_grant.POLICY_SET, namespace=NAMESPACE),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                grants=[
                    Rule.egress(
                        hosts=[APP_SERVICE.fqdn], cluster_internal=True, methods=["GET"], paths=["/test-runtime-grant"]
                    )
                ]
            )
        ),
    )
    return AppFixture(construct=service, service=APP_SERVICE, origin=env.app.origin, operator_tokens=OPERATOR_TOKENS)


def add_mcp_edge(chart: Chart, env: Environment) -> Construct:
    return mcp_edge.McpEdge(
        chart,
        "mcp-edge",
        env,
        database_url=Database.MCP_EDGE.url(chart, namespace=env.namespace),
        placement=None,
        registry_secret_name=None,
        image_pull_policy=ImagePullPolicy.IF_NOT_PRESENT,
        memory_request=Size.mebibytes(32),
    )


# The scripted model fails a turn with one HTTP error; Codex must not retry it.
_CODEX_CONFIG = {
    "model_providers.agentplane.request_max_retries": 0,
    "model_providers.agentplane.stream_max_retries": 2,
}


def add_pod_setup(chart: Chart, env: Environment) -> environment_pod.PodSetup:
    workload_pod.add_tool_config(chart, env)
    environment_sidecar_resources = k8s.ResourceRequirements(
        requests={
            "cpu": k8s.Quantity.from_string(Cpu.millis(10).amount),
            "memory": k8s.Quantity.from_string(Size.mebibytes(32).as_string()),
        }
    )
    return environment_pod.PodSetup(
        Construct(chart, "environment-workload"),
        "pod-setup",
        env,
        image=ENVIRONMENT_TOOLS_IMAGE,
        # Sized so the pod suites' concurrent Environments fit the nested node; the limits make an
        # outgrown request an OOM kill rather than a silent squeeze. Measured working sets:
        # `memory/peaks.json` in the suite's undeclared outputs.
        environment_runtime_resources=k8s.ResourceRequirements(
            requests={
                "cpu": k8s.Quantity.from_string(Cpu.millis(500).amount),
                "memory": k8s.Quantity.from_string(Size.mebibytes(256).as_string()),
            },
            limits={"memory": k8s.Quantity.from_string(Size.gibibytes(1).as_string())},
        ),
        sidecar_resources=environment_sidecar_resources,
        image_pull_secret_names=(),
        trust_mounts=workload_pod.egress_proxy_mounts(),
        codex_config_values=_CODEX_CONFIG,
    )


def _fixture_vm_firmware(kernel_args: str) -> VirtualMachineSpecTemplateSpecDomainFirmware:
    return VirtualMachineSpecTemplateSpecDomainFirmware(
        kernel_boot=VirtualMachineSpecTemplateSpecDomainFirmwareKernelBoot(
            kernel_args=kernel_args,
            container=VirtualMachineSpecTemplateSpecDomainFirmwareKernelBootContainer(
                image=_VM_GUEST_BOOT_IMAGE,
                image_pull_policy="IfNotPresent",
                kernel_path="/boot/vmlinuz",
                initrd_path="/boot/initramfs.cpio",
            ),
        )
    )


def add_vm_setup(
    chart: Chart, env: Environment, pod_setup: environment_pod.PodSetup, *, guest_root_host_disk: bool
) -> None:
    """Compose the VM setup from the fixture's runner Pod.

    `guest_root_host_disk` attaches the guest root as a read-only host disk at `guest_root.HOST_PATH`
    instead of a containerDisk the stack must import (issue #20575)."""
    root_disk = HostDiskRoot(str(guest_root.HOST_PATH)) if guest_root_host_disk else _VM_GUEST_ROOT_IMAGE
    scope = chart
    relay_settings = pod_setup.add_launcher_relay_settings(name="launcher-relay-egress-sidecar")
    launcher_relay.LauncherRelayPolicy(
        scope,
        "launcher-relay",
        namespace=env.namespace,
        relay_template=pod_setup.add_launcher_relay_template(name="launcher-relay"),
        settings_config_map=relay_settings,
    )
    config = ConfigMap(
        scope,
        "environment-vm-config",
        metadata=ApiObjectMetadata(name=f"{environment_vm.NAME}-config", namespace=env.namespace),
        data=environment_guest.guest_config_data(
            env, codex_readiness=_VM_CODEX_READINESS, codex_config_values=_CODEX_CONFIG
        ),
    )
    environment_vm.VmSetup(
        scope,
        "environment-vm-setup",
        env,
        root_image=root_disk,
        root_disk_serial=_VM_GUEST_ROOT_SERIAL,
        firmware=_fixture_vm_firmware(_VM_GUEST_KERNEL_ARGS),
        config_map=config,
        labels=environment_pod.ENVIRONMENT_RUNTIME_LABELS,
    )


def add_policy_controller(chart: Chart, env: Environment, *, include_observer: bool) -> None:
    workload_tls.certificate(
        chart,
        "policy-manager-test-client",
        env,
        name="policy-manager-test-workload",
        secret_name="policy-manager-test-workload-tls",
        uri=CROSSPLANE_PROVIDER_AGENTPLANE_URI,
    )
    workload_reader_namespaces = {
        ACTIONS_URI: {NAMESPACE},
        docs.URI: {NAMESPACE},
        EGRESS_PROXY_URI: {NAMESPACE},
        SESSIONS_URI: {NAMESPACE},
        HISTORY_SERVICE_URI: {NAMESPACE},
        LLM_INGRESS_URI: {NAMESPACE},
        ENVIRONMENT_CONTROLLER_URI: {NAMESPACE},
    }
    if include_observer:
        workload_reader_namespaces[GITHUB_OBSERVER_URI] = {NAMESPACE}
    controller = policy_controller.PolicyController(
        chart,
        "policy-controller",
        env,
        workload_namespaces={NAMESPACE},
        # The standing scope is the policy-manager test client's, standing in for the Crossplane provider.
        workload_writer_namespaces=config_pb2.WorkloadWriterNamespaces(
            environment_controller=[NAMESPACE], standing=[NAMESPACE]
        ),
        # The standalone ingress resolves workload credentials through this scoped PolicyService reader.
        workload_reader_namespaces=workload_reader_namespaces,
        database_url=Database.POLICY.url(chart, namespace=env.namespace),
        policy_manager_services={CROSSPLANE_PROVIDER_AGENTPLANE_URI},
        crossplane_provider_agentplane=None,
        placement=None,
        registry_secret_name=None,
        memory_request=Size.mebibytes(32),
        memory_limit=None,
    )
    policy_controller_rbac.PolicyControllerRbac(
        chart, "policy-controller-rbac", env, account=controller.account, workload_namespaces={NAMESPACE}
    )


def add_model_credentials(chart: Chart, env: Environment, *, models: Models) -> None:
    key = models.key if isinstance(models, PublicLiteLLM) else "unused-without-litellm"
    add_secret(chart, _LITELLM_KEY_SECRET, {"api-key": key})
    EgressCredentials(
        chart, "egress-credentials", namespace=env.egress.credentials_namespace, proxy_namespace=NAMESPACE
    )
    # Scenarios create temporary accounts after the fixture is deployed.
    KubernetesAccounts(
        chart,
        "kubernetes-accounts",
        namespace=kubernetes_accounts_namespace(NAMESPACE),
        proxy_namespace=NAMESPACE,
        impersonate="all",
    )
    if isinstance(models, PublicLiteLLM):
        add_secret(chart, _LITELLM_KEY_SECRET, {"api-key": key}, namespace=env.egress.credentials_namespace)


def _litellm_url(models: Models) -> str:
    match models:
        case PublicLiteLLM():
            return "https://litellm.allegedly.works"
        case LocalModel(url=url):
            return url
