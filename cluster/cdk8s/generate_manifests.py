"""Dispatch manifest generation to each component's local cdk8s helpers."""

import argparse
import functools
from pathlib import Path

from cdk8s import App
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecDeletionPolicy
from python.runfiles import Runfiles

from agentplane.crds.generate import CRD_FILES
from cluster.cdk8s import (
    agent_machine_access,
    agent_namespace_rbac,
    agent_rbac_base,
    agent_sandbox,
    agent_shared_rbac,
    agentplane_crds,
    aiquota,
    airlock,
    alloy_otlp_bearer,
    attendant,
    buildbuddy_executor,
    buildbuddy_kvm_worker,
    buildbuddy_provider,
    claude_sandbox_secrets,
    claude_session_sync,
    cpap_sync,
    crossplane,
    crossplane_forgejo_agentydragon,
    crossplane_provider_agentplane,
    descheduler,
    dns_automation,
    ducktape_flux,
    etcd,
    external_creds,
    external_dns,
    flux,
    flux_image_automation_ghcr,
    flux_monitoring,
    flux_sources,
    flux_system_vpa,
    flux_webhook,
    flux_webhook_token,
    gateway,
    github_branch_protection,
    github_tf,
    goldilocks,
    google_mcp,
    ha_mcp,
    headlamp,
    hubble_ui,
    keda,
    kube_api_proxy,
    kube_system,
    kubectl_passthrough_mcp,
    langfuse,
    loki_read_proxy,
    mcp_oauth_state,
    metrics_server,
    node_feature_discovery,
    ntfy,
    nvidia_device_plugin,
    nvidia_runtimeclass,
    opentofu,
    piraeus,
    platform_monitoring,
    proxmox_proxy,
    reflector,
    reloader,
    roaming_node_controller,
    route53_domain_delegation,
    seaweedfs_csi,
    session_archive,
    session_backup,
    talos_cloud_controller_manager,
    tana_mcp,
    terraform,
    tofu_controller_release,
    tofu_state,
    user_agentydragon,
    valkey,
    volsync,
    vpa,
    website,
)
from cluster.cdk8s.activitywatch import app as activitywatch_app
from cluster.cdk8s.agentplane import (
    binding_delegation,
    db_backups as agentplane_staging_db_backups,
    gaffer_archive,
    generation as agentplane_generation,
    staging,
    staging_vpa,
)
from cluster.cdk8s.artifact_generators import (
    artifact,
    artifact_generators as artifact_generators_factory,
    write_artifact_generators,
)
from cluster.cdk8s.att_gateway_exporter import access_code as att_gateway_access_code, app as att_gateway_exporter_app
from cluster.cdk8s.atuin import server as atuin_server, user_provisioner as atuin_user_provisioner
from cluster.cdk8s.authentik import (
    app as authentik_app,
    db as authentik_db,
    db_backups as authentik_db_backups,
    flux_kustomizations as authentik_flux_kustomizations,
    jwt_rotation as authentik_jwt_rotation,
    namespace as authentik_namespace,
    proxy_routes as authentik_proxy_routes,
    sso_providers,
    tf as authentik_tf,
)
from cluster.cdk8s.cdviz import (
    collector as cdviz_collector,
    dashboards as cdviz_dashboards,
    database as cdviz_database,
    github_webhook as cdviz_github_webhook,
)
from cluster.cdk8s.cert_manager import (
    app as cert_manager_app,
    cluster_ca as cert_manager_cluster_ca,
    config as cert_manager_config,
    environment as cert_manager_environment,
    trust as cert_manager_trust,
)
from cluster.cdk8s.cli_proxy_api import cli_proxy_api
from cluster.cdk8s.clickhouse import (
    installation as clickhouse_installation,
    operator as clickhouse_operator,
    schema as clickhouse_schema,
)
from cluster.cdk8s.cnpg import operator
from cluster.cdk8s.dcgm_exporter import exporter as dcgm_exporter_exporter
from cluster.cdk8s.external_secrets import (
    config as external_secrets_config,
    flux_kustomizations as external_secrets_flux_kustomizations,
    operator as external_secrets_operator,
)
from cluster.cdk8s.fleet_rules import add_fleet_rules
from cluster.cdk8s.forgejo import (
    app as forgejo_app,
    budget_namespace as forgejo_budget_namespace,
    cache as forgejo_cache,
    claude as forgejo_claude,
    crossplane_roots as forgejo_crossplane_roots,
    db as forgejo_db,
    flux_kustomizations as forgejo_flux_kustomizations,
    gitops_modules as forgejo_gitops_modules,
    namespace as forgejo_namespace,
    token_rotation as forgejo_token_rotation,
)
from cluster.cdk8s.forgejo_registry import chart as forgejo_images, image_automation as forgejo_image_automation
from cluster.cdk8s.gaffer_private_source import (
    flux_kustomizations as gaffer_private_source_flux_kustomizations,
    source as gaffer_private_source,
)
from cluster.cdk8s.gatus import app as gatus_app, sso as gatus_sso
from cluster.cdk8s.generation import copy_source_file, write_directory, write_generated_readme
from cluster.cdk8s.github_exporter import app as github_exporter_app
from cluster.cdk8s.github_secrets_sync import (
    secrets as github_secrets_sync_secrets,
    workspace as github_secrets_sync_workspace,
)
from cluster.cdk8s.gitlab import (
    app as gitlab_app,
    bootstrap as gitlab_bootstrap,
    delivery as gitlab_delivery,
    demo as gitlab_demo,
    dependencies as gitlab_dependencies,
    flux as gitlab_flux,
    runner as gitlab_runner,
)
from cluster.cdk8s.gitlab_spike import (
    app as gitlab_spike_app,
    bootstrap as gitlab_spike_bootstrap,
    demo as gitlab_spike_demo,
    dependencies as gitlab_spike_dependencies,
    flux as gitlab_spike_flux,
)
from cluster.cdk8s.grocy import app as grocy_app, mcp as grocy_mcp, user_perms as grocy_user_perms
from cluster.cdk8s.haku import (
    charts as haku_charts,
    flux_kustomizations as haku_flux_kustomizations,
    forgejo_tea as haku_forgejo_tea,
    mailbox as haku_mailbox,
    namespace as haku_namespace,
    rbac as haku_rbac,
    ui_image_webhook as haku_ui_image_webhook,
    workloads as haku_workloads,
    workspaces as haku_workspaces,
)
from cluster.cdk8s.haku_ci import runner as haku_ci_runner
from cluster.cdk8s.home_assistant import (
    app as home_assistant_app,
    backup as home_assistant_backup,
    db as home_assistant_db,
    namespace as home_assistant_namespace,
)
from cluster.cdk8s.infra_drift import drift_watch
from cluster.cdk8s.kubevirt import (
    app as kubevirt_app,
    cdi as kubevirt_cdi,
    operators as kubevirt_operators,
    vpa as kubevirt_vpa,
)
from cluster.cdk8s.kyverno import app as kyverno_app, policies as kyverno_policies
from cluster.cdk8s.litellm import (
    buildbuddy_crossplane as litellm_buildbuddy_crossplane,
    crossplane_keys as litellm_crossplane_keys,
    database as litellm_database,
    keys as litellm_keys,
    namespace as litellm_namespace,
    proxy as litellm_proxy,
    secrets as litellm_secrets,
)
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT, PARKED_ROOT
from cluster.cdk8s.matrix import matrix, user_provisioner as matrix_user_provisioner
from cluster.cdk8s.monitoring import (
    aiquota_analytics,
    alloy,
    alloy_otlp_bearer_token,
    cilium_monitoring,
    flux_annotations,
    flux_kustomizations as monitoring_flux_kustomizations,
    gateway_probe,
    grafana_helmrepository,
    grafana_instance,
    grafana_operator,
    home_application_probes,
    home_switch as monitoring_home_switch,
    loki,
    mimir,
    mktxp as monitoring_mktxp,
    namespace as monitoring_namespace,
    rules as monitoring_rules,
    smokeping,
    stack as monitoring_stack,
    talos_logs,
    tempo,
)
from cluster.cdk8s.nix_cache import attic as nix_cache_attic
from cluster.cdk8s.oci_cache import flux_kustomizations as oci_cache_flux_kustomizations, zot as oci_cache_zot
from cluster.cdk8s.ollama import app as ollama_app, tabby
from cluster.cdk8s.parked import (
    augur_evidence as parked_augur_evidence,
    flux_kustomizations as parked_flux_kustomizations,
    haku_openclaw_spike_backup,
)
from cluster.cdk8s.plaid_mcp import component as plaid_mcp_component
from cluster.cdk8s.platform_sessions import app as platform_sessions_app, remote as platform_sessions_remote
from cluster.cdk8s.public_coder import app as public_coder_app, backup as public_coder_backup
from cluster.cdk8s.seaweedfs import (
    cluster as seaweedfs_cluster,
    drivefs_artifacts_bucket as seaweedfs_drivefs_artifacts_bucket,
    external_credentials as seaweedfs_external_credentials,
    loom_gym_bucket as seaweedfs_loom_gym_bucket,
    monitoring as seaweedfs_monitoring,
    namespace as seaweedfs_namespace,
    operator_release as seaweedfs_operator_release,
    pr_visuals_bucket as seaweedfs_pr_visuals_bucket,
    public_s3 as seaweedfs_public_s3,
)
from cluster.cdk8s.snapshot_controller import flux_kustomizations as snapshot_controller_flux_kustomizations
from cluster.cdk8s.ssh_mcp import backend as ssh_mcp_backend, config as ssh_mcp_config, generation as ssh_mcp_generation
from cluster.cdk8s.sshpiper_crds import flux_kustomizations as sshpiper_crds_flux_kustomizations
from cluster.cdk8s.study_casino import app as study_casino_app
from cluster.scripts import nebula_mesh
from devinfra.bazel.workspace import get_build_workspace_directory


def generate_manifests(root: Path) -> None:
    """Write every converted directory's generated manifests under ``root``."""
    write_generated_readme(root)
    gitlab_demo.write_manifests(root)
    gitlab_spike_demo.write_manifests(root)
    mesh = nebula_mesh.load(Runfiles.CreateOrRaise().root() / "ducktape/nebula-mesh.json")
    agentplane_staging_resource_chart = agentplane_generation.write_environment_manifests(
        root, staging.LAYOUT, staging.chart
    )
    agentplane_staging_health_checks = agentplane_generation.environment_health_checks(
        agentplane_staging_resource_chart, staging.ENV.namespace
    )
    public_coder_app.write_manifests(root)
    ssh_config = ssh_mcp_config.load()
    seaweedfs_cluster.write_manifests(root)
    litellm_namespace.write_manifests(root)
    litellm_proxy_chart = litellm_proxy.write_manifests(root, mesh)
    litellm_database_chart = litellm_database.write_manifests(root)
    litellm_secrets.write_manifests(root)
    authentik_namespace.write_manifests(root)
    authentik_db.write_manifests(root)
    authentik_app.write_manifests(root)
    authentik_proxy_routes.write_manifests(root)
    home_assistant_namespace.write_manifests(root)
    home_assistant_app.write_manifests(root)
    home_assistant_backup.write_manifests(root)
    home_assistant_db.write_manifests(root)
    grocy_mcp.write_manifests(root)
    for household in grocy_app.HOUSEHOLDS:
        grocy_app.write_manifests(root, household, mcp_dir=grocy_mcp.output_dir(household))
    grocy_user_perms.write_manifests(root)
    oci_cache_zot.write_manifests(root)
    tana_mcp.write_manifests(root)
    parked_augur_evidence.write_manifests(root)
    ducktape_flux.write_manifests(root)
    flux_sources.write_manifests(root)

    flux_output = root / f"{HAND_WRITTEN_ROOT}/flux"
    flux_output.mkdir(parents=True, exist_ok=True)
    flux_app = App(outdir=str(flux_output))
    flux_chart = flux.kustomizations_chart(flux_app)
    host_firewall_artifact = artifact("host-firewall", f"{HAND_WRITTEN_ROOT}/host-firewall")
    flux.flux_kustomization(
        flux_chart, "host-firewall", write_directory(root, host_firewall_artifact, siblings=["canary.yaml"])
    )
    agentplane_crds_artifact = artifact("agentplane-crds", agentplane_crds.OUTPUT_DIR)
    agentplane_crds_kustomization = agentplane_crds.agentplane_crds(
        flux_chart, write_directory(root, agentplane_crds_artifact, siblings=CRD_FILES)
    )
    agent_sandbox_controller_artifact = artifact("agent-sandbox-controller", agent_sandbox.CONTROLLER_DIR)
    agent_sandbox_controller_kustomization = flux.flux_kustomization(
        flux_chart,
        "agent-sandbox-controller",
        write_directory(
            root,
            agent_sandbox_controller_artifact,
            remote_resources=[agent_sandbox.RELEASE],
            patch_charts=[agent_sandbox.controller_patches],
        ),
        timeout="5m",
        description=(
            f"kubernetes-sigs/agent-sandbox {agent_sandbox.VERSION} combined release asset "
            "(Sandbox, SandboxTemplate, SandboxClaim, SandboxWarmPool CRDs)."
        ),
    )
    artifact_generators_factory(flux_chart)
    external_secrets_crds_kustomization = external_secrets_flux_kustomizations.external_secrets_crds(flux_chart)
    flux_image_automation_ghcr_artifact = artifact("flux-image-automation-ghcr", flux_image_automation_ghcr.OUTPUT_DIR)
    flux_image_automation_ghcr_kustomization = flux.flux_kustomization(
        flux_chart,
        "flux-image-automation-ghcr",
        write_directory(root, flux_image_automation_ghcr_artifact, flux_image_automation_ghcr.automation_chart),
        retry_interval=None,
        wait=None,
    )
    haku_namespace_artifact = artifact(haku_namespace.NAME, haku_namespace.OUTPUT_DIR)
    haku_namespace_kustomization = flux.flux_kustomization(
        flux_chart,
        haku_namespace.NAME,
        write_directory(root, haku_namespace_artifact, haku_namespace.chart),
        retry_interval=None,
        wait=None,
        timeout="2m",
    )
    kube_api_proxy_app = App()
    kube_api_proxy_chart = kube_api_proxy.chart(kube_api_proxy_app)
    kube_api_proxy_artifact = artifact("kube-api-proxy", kube_api_proxy.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        kube_api_proxy.NAME,
        write_directory(root, kube_api_proxy_artifact, app=kube_api_proxy_app),
        wait=None,
        health_checks=flux.health_checks(kube_api_proxy_chart, ["Deployment", "HTTPRoute"]),
    )
    kubevirt_cdi_operator_artifact = artifact("kubevirt-cdi-operator", kubevirt_operators.CDI_OPERATOR_DIR)
    cdi_operator_kustomization = flux.flux_kustomization(
        flux_chart,
        "cdi-operator",
        write_directory(
            root,
            kubevirt_cdi_operator_artifact,
            remote_resources=[kubevirt_operators.CDI_OPERATOR_RELEASE],
            patch_charts=[kubevirt_operators.cdi_operator_namespace_patch],
            json6902_patches=[kubevirt_operators.CDI_OPERATOR_ON_HIL],
        ),
        timeout="10m",
    )
    kubevirt_operator_artifact = artifact("kubevirt-operator", kubevirt_operators.VIRT_OPERATOR_DIR)
    kubevirt_operator_kustomization = flux.flux_kustomization(
        flux_chart,
        "kubevirt-operator",
        write_directory(
            root,
            kubevirt_operator_artifact,
            kubevirt_operators.virt_operator_chart,
            remote_resources=[kubevirt_operators.VIRT_OPERATOR_RELEASE],
            patch_charts=[kubevirt_operators.virt_operator_namespace_patch],
            json6902_patches=[kubevirt_operators.VIRT_OPERATOR_ON_HIL, kubevirt_operators.VIRT_OPERATOR_AVAILABILITY],
        ),
        timeout="10m",
    )
    kyverno_artifact = artifact("kyverno", kyverno_app.OUTPUT_DIR)
    kyverno_kustomization = kyverno_app.kyverno(flux_chart, write_directory(root, kyverno_artifact, kyverno_app.chart))
    crossplane_artifact = artifact("crossplane", crossplane.OUTPUT_DIR)
    crossplane_kustomization = crossplane.crossplane(
        flux_chart, write_directory(root, crossplane_artifact, crossplane.chart), kyverno_kustomization
    )
    monitoring_crds_kustomization = monitoring_flux_kustomizations.monitoring_crds(flux_chart)
    grafana_helmrepository_artifact = artifact("grafana-helmrepository", grafana_helmrepository.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        "grafana-helmrepository",
        write_directory(root, grafana_helmrepository_artifact, grafana_helmrepository.chart),
        timeout="5m",
    )
    monitoring_namespace_artifact = artifact("monitoring-namespace", monitoring_namespace.OUTPUT_DIR)
    monitoring_namespace_kustomization = flux.flux_kustomization(
        flux_chart,
        "monitoring-namespace",
        write_directory(root, monitoring_namespace_artifact, monitoring_namespace.chart),
        depends_on=[],
    )
    node_feature_discovery_artifact = artifact("node-feature-discovery", node_feature_discovery.OUTPUT_DIR)
    node_feature_discovery_kustomization = flux.flux_kustomization(
        flux_chart,
        node_feature_discovery.NAME,
        write_directory(root, node_feature_discovery_artifact, node_feature_discovery.chart),
        timeout="5m",
    )
    nvidia_runtimeclass_artifact = artifact("nvidia-runtimeclass", nvidia_runtimeclass.OUTPUT_DIR)
    nvidia_runtimeclass.nvidia_runtimeclass(
        flux_chart, write_directory(root, nvidia_runtimeclass_artifact, nvidia_runtimeclass.chart)
    )
    gecko_namespace_artifact = artifact("gecko-namespace", f"{PARKED_ROOT}/gecko/namespace")
    gecko_namespace_kustomization = parked_flux_kustomizations.gecko_namespace(flux_chart, gecko_namespace_artifact)
    reflector_artifact = artifact("reflector", reflector.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart, reflector.NAME, write_directory(root, reflector_artifact, reflector.chart), timeout="5m"
    )
    snapshot_controller_flux_kustomizations.snapshot_controller_crds(flux_chart)
    piraeus_operator_artifact = artifact("piraeus-operator", piraeus.OPERATOR_OUTPUT_DIR)
    piraeus_operator_kustomization = piraeus.operator_kustomization(
        flux_chart, write_directory(root, piraeus_operator_artifact, piraeus.operator_chart)
    )
    sshpiper_crds_flux_kustomizations.sshpiper_crds(flux_chart)
    talos_cloud_controller_manager_artifact = artifact(
        "talos-cloud-controller-manager", talos_cloud_controller_manager.OUTPUT_DIR
    )
    flux.flux_kustomization(
        flux_chart,
        talos_cloud_controller_manager.NAME,
        write_directory(
            root,
            talos_cloud_controller_manager_artifact,
            talos_cloud_controller_manager.helmrepository_chart,
            siblings=[talos_cloud_controller_manager.write_helmrelease(root)],
        ),
        interval="30m",
        target_namespace=talos_cloud_controller_manager.NAMESPACE,
    )
    user_agentydragon_artifact = artifact("user-agentydragon", user_agentydragon.OUTPUT_DIR)
    user_agentydragon_kustomization = flux.flux_kustomization(
        flux_chart,
        user_agentydragon.NAME,
        # The SOPS sibling turns on Flux decryption.
        write_directory(
            root, user_agentydragon_artifact, user_agentydragon.chart, siblings=["atuin-user-password.sops.yaml"]
        ),
        wait=None,
        timeout="10m",
    )
    valkey_app = App()
    valkey_chart = valkey.chart(valkey_app)
    valkey_artifact = artifact("valkey", valkey.OUTPUT_DIR)
    valkey_kustomization = flux.flux_kustomization(
        flux_chart,
        valkey.NAME,
        write_directory(root, valkey_artifact, app=valkey_app),
        wait=None,
        health_checks=flux.health_checks(valkey_chart, ["HelmRelease"]),
    )
    gaffer_private_source_artifact = artifact("gaffer-private-source", gaffer_private_source.OUTPUT_DIR)
    gaffer_private_source.gaffer_private_source(
        flux_chart,
        write_directory(root, gaffer_private_source_artifact, gaffer_private_source.chart),
        flux_image_automation_ghcr_kustomization,
    )
    kubevirt_artifact = artifact("kubevirt", kubevirt_app.OUTPUT_DIR)
    kubevirt_kustomization = kubevirt_app.kubevirt(
        flux_chart, write_directory(root, kubevirt_artifact, kubevirt_app.chart), kubevirt_operator_kustomization
    )
    haku_rbac_artifact = artifact(haku_rbac.NAME, haku_rbac.OUTPUT_DIR)
    haku_rbac_kustomization = flux.flux_kustomization(
        flux_chart,
        haku_rbac.NAME,
        write_directory(root, haku_rbac_artifact, haku_rbac.chart),
        retry_interval=None,
        wait=None,
        timeout="2m",
        depends_on=[flux.flux_kustomization_depends_on(haku_namespace_kustomization)],
    )
    descheduler_artifact = artifact("descheduler", descheduler.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        descheduler.NAME,
        write_directory(root, descheduler_artifact, descheduler.chart, descheduler.rbac_chart),
        depends_on=[flux.flux_kustomization_depends_on(kyverno_kustomization)],
        timeout="5m",
    )
    buildbuddy_executor_artifact = artifact("buildbuddy-executor", buildbuddy_executor.OUTPUT_DIR)
    buildbuddy_executor_kustomization = buildbuddy_executor.buildbuddy_executor(
        flux_chart, buildbuddy_executor_artifact, kubevirt_kustomization, kyverno_kustomization
    )
    kyverno_policies_artifact = artifact("kyverno-policies", kyverno_policies.OUTPUT_DIR)
    kyverno_policies_kustomization = flux.flux_kustomization(
        flux_chart,
        kyverno_policies_artifact.name,
        write_directory(root, kyverno_policies_artifact, *kyverno_policies.CHARTS),
        depends_on=[flux.flux_kustomization_depends_on(kyverno_kustomization)],
        interval="5m",
        timeout="2m",
    )
    keda_artifact = artifact("keda", keda.OUTPUT_DIR)
    keda_kustomization = flux.flux_kustomization(
        flux_chart,
        keda.NAME,
        write_directory(root, keda_artifact, keda.chart),
        timeout="5m",
        depends_on=[flux.flux_kustomization_depends_on(kyverno_kustomization)],
    )
    metrics_server_artifact = artifact("metrics-server", metrics_server.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        metrics_server.NAME,
        write_directory(root, metrics_server_artifact, metrics_server.chart),
        timeout="5m",
        depends_on=[
            # Kyverno webhook must be ready before creating workloads
            flux.flux_kustomization_depends_on(kyverno_kustomization)
        ],
    )
    cdi_artifact = artifact("cdi", kubevirt_cdi.OUTPUT_DIR)
    reloader_artifact = artifact("reloader", reloader.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        reloader.NAME,
        write_directory(root, reloader_artifact, reloader.chart),
        interval="10m0s",
        timeout="5m",
        depends_on=[flux.flux_kustomization_depends_on(kyverno_kustomization)],
    )
    cdi_kustomization = kubevirt_cdi.cdi(
        flux_chart, write_directory(root, cdi_artifact, kubevirt_cdi.chart), cdi_operator_kustomization
    )
    clickhouse_operator_artifact = artifact("clickhouse-operator", clickhouse_operator.OUTPUT_DIR)
    clickhouse_operator_kustomization = clickhouse_operator.clickhouse_operator(
        flux_chart,
        write_directory(
            root,
            clickhouse_operator_artifact,
            clickhouse_operator.namespace_chart,
            clickhouse_operator.helmrelease_chart,
            siblings=["operator-values.sops.yaml"],
        ),
        monitoring_crds_kustomization,
    )
    platform_monitoring_artifact = artifact("platform-monitoring", platform_monitoring.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        platform_monitoring.NAME,
        write_directory(
            root,
            platform_monitoring_artifact,
            flux_monitoring.chart,
            cilium_monitoring.chart,
            lambda app: etcd.chart(app, mesh),
            monitoring_rules.chart,
            seaweedfs_monitoring.chart,
        ),
        depends_on=flux.flux_kustomization_depends_on_many(
            # The PodMonitor, ServiceMonitor and PrometheusRule CRDs.
            monitoring_crds_kustomization
        ),
    )
    monitoring_gateway_probe_artifact = artifact("monitoring-gateway-probe", gateway_probe.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        "monitoring-gateway-probe",
        write_directory(
            root,
            monitoring_gateway_probe_artifact,
            functools.partial(gateway_probe.chart, mesh=mesh),
            namespace=monitoring_namespace.NAMESPACE,
            config_map_generator=[gateway_probe.CONFIG_MAP],
        ),
        timeout="5m",
        depends_on=[
            # the PodMonitor and PrometheusRule CRDs
            flux.flux_kustomization_depends_on(monitoring_crds_kustomization)
        ],
    )
    monitoring_smokeping_artifact = artifact("monitoring-smokeping", smokeping.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        f"{monitoring_namespace.NAMESPACE}-{smokeping.NAME}",
        write_directory(root, monitoring_smokeping_artifact, functools.partial(smokeping.chart, mesh=mesh)),
        timeout="5m",
        depends_on=[
            # the PodMonitor and PrometheusRule CRDs
            flux.flux_kustomization_depends_on(monitoring_crds_kustomization)
        ],
        description="ICMP loss and RTT from optiplex and wyrm2 to home LAN and OVH targets.",
    )
    monitoring_home_application_probes_artifact = artifact(
        "monitoring-home-application-probes", home_application_probes.OUTPUT_DIR
    )
    flux.flux_kustomization(
        flux_chart,
        f"{monitoring_namespace.NAMESPACE}-{home_application_probes.NAME}",
        write_directory(
            root,
            monitoring_home_application_probes_artifact,
            home_application_probes.chart,
            namespace=monitoring_namespace.NAMESPACE,
            config_map_generator=[home_application_probes.CONFIG_MAP],
        ),
        timeout="5m",
        depends_on=[
            # The PodMonitor CRD is owned by monitoring-crds.
            flux.flux_kustomization_depends_on(monitoring_crds_kustomization)
        ],
        description="Direct TCP and HTTPS connectivity probes from optiplex and wyrm2.",
    )
    grafana_operator_app = App()
    grafana_operator_chart = grafana_operator.chart(grafana_operator_app)
    grafana_operator_artifact = artifact("grafana-operator", grafana_operator.OUTPUT_DIR)
    grafana_operator_kustomization = grafana_operator.grafana_operator(
        flux_chart,
        write_directory(root, grafana_operator_artifact, app=grafana_operator_app),
        monitoring_namespace_kustomization,
        health_checks=flux.health_checks(grafana_operator_chart, ["HelmRelease"]),
    )
    nvidia_device_plugin_artifact = artifact("nvidia-device-plugin", nvidia_device_plugin.OUTPUT_DIR)
    nvidia_device_plugin_kustomization = flux.flux_kustomization(
        flux_chart,
        nvidia_device_plugin.NAME,
        write_directory(root, nvidia_device_plugin_artifact, nvidia_device_plugin.chart),
        timeout="5m",
    )
    cert_manager_artifact = artifact("cert-manager", cert_manager_app.OUTPUT_DIR)
    cert_manager_kustomization = flux.flux_kustomization(
        flux_chart,
        cert_manager_app.NAME,
        write_directory(root, cert_manager_artifact, cert_manager_app.chart),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            # the ServiceMonitor/PodMonitor CRD
            monitoring_crds_kustomization
        ),
    )
    piraeus_cluster_artifact = artifact("piraeus-cluster", piraeus.CLUSTER_OUTPUT_DIR)
    piraeus_cluster_kustomization = piraeus.cluster_kustomization(
        flux_chart,
        write_directory(root, piraeus_cluster_artifact, piraeus.cluster_chart),
        piraeus_operator_kustomization,
        cert_manager_kustomization,
        monitoring_crds_kustomization,
    )
    seaweedfs_operator_artifact = artifact("seaweedfs-operator", seaweedfs_operator_release.OUTPUT_DIR)
    seaweedfs_operator_kustomization = flux.flux_kustomization(
        flux_chart,
        seaweedfs_operator_release.NAME,
        write_directory(root, seaweedfs_operator_artifact, seaweedfs_namespace.chart, seaweedfs_operator_release.chart),
        suspend=False,
        timeout="5m",
    )
    snapshot_controller_flux_kustomizations.snapshot_controller(flux_chart)
    haku_forgejo_tea_artifact = artifact(haku_forgejo_tea.NAME, haku_forgejo_tea.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        haku_forgejo_tea.NAME,
        write_directory(root, haku_forgejo_tea_artifact, siblings=["haku-forgejo-tea.sops.yaml"]),
        timeout="5m",
        depends_on=[
            # haku-sandbox ns the secret lives in
            flux.flux_kustomization_depends_on(haku_rbac_kustomization)
        ],
        description=(
            "Forgejo API token Reflector mirrors into haku-ci's KEDA scaler. "
            "Split out of haku/managed-agent so haku-ci doesn't depend on the "
            "(parked) worker."
        ),
    )
    claude_rbac_app = App()
    claude_rbac_chart = agent_rbac_base.chart(claude_rbac_app)
    claude_rbac_artifact = artifact("claude-rbac", agent_rbac_base.OUTPUT_DIR)
    claude_rbac_kustomization = agent_rbac_base.claude_rbac(
        flux_chart,
        write_directory(root, claude_rbac_artifact, app=claude_rbac_app),
        kyverno_policies_kustomization,
        health_checks=flux.health_checks(claude_rbac_chart, ["Namespace"]),
    )
    vpa_artifact = artifact("vpa", vpa.OUTPUT_DIR)
    vpa_kustomization = flux.flux_kustomization(
        flux_chart,
        vpa.NAME,
        write_directory(root, vpa_artifact, vpa.chart),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(kyverno_kustomization),
    )
    kubevirt_vpa_artifact = artifact(kubevirt_vpa.NAME, kubevirt_vpa.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        kubevirt_vpa.NAME,
        write_directory(root, kubevirt_vpa_artifact, kubevirt_vpa.chart),
        depends_on=flux.flux_kustomization_depends_on_many(
            vpa_kustomization, kubevirt_kustomization, cdi_kustomization
        ),
    )
    flux_system_vpa_artifact = artifact(flux_system_vpa.NAME, flux_system_vpa.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        flux_system_vpa.NAME,
        write_directory(root, flux_system_vpa_artifact, flux_system_vpa.chart),
        depends_on=flux.flux_kustomization_depends_on_many(vpa_kustomization),
    )
    dcgm_exporter_artifact = artifact("dcgm-exporter", dcgm_exporter_exporter.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        dcgm_exporter_exporter.NAME,
        write_directory(
            root,
            dcgm_exporter_artifact,
            dcgm_exporter_exporter.chart,
            namespace=dcgm_exporter_exporter.NAMESPACE,
            config_map_generator=[dcgm_exporter_exporter.COUNTERS_CONFIG_MAP],
        ),
        timeout="2m",
        depends_on=flux.flux_kustomization_depends_on_many(
            # the PodMonitor CRD
            monitoring_crds_kustomization
        ),
    )
    cert_manager_trust_artifact = artifact("cert-manager-trust", cert_manager_trust.OUTPUT_DIR)
    cert_manager_trust_kustomization = flux.flux_kustomization(
        flux_chart,
        "cert-manager-trust",
        write_directory(root, cert_manager_trust_artifact, cert_manager_trust.chart),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            cert_manager_kustomization,
            # Kyverno VWC must be operational before creating resources
            kyverno_kustomization,
        ),
    )
    cnpg_artifact = artifact("cnpg", operator.OUTPUT_DIR)
    cnpg_kustomization = flux.flux_kustomization(
        flux_chart,
        operator.NAME,
        write_directory(root, cnpg_artifact, operator.chart),
        timeout="10m",
        # The plugin-barman-cloud chart renders a cert-manager Issuer and Certificates.
        depends_on=[flux.flux_kustomization_depends_on(cert_manager_kustomization)],
    )
    external_secrets_operator_artifact = artifact("external-secrets-operator", external_secrets_operator.OUTPUT_DIR)
    external_secrets_operator_kustomization = external_secrets_operator.external_secrets_operator(
        flux_chart,
        write_directory(root, external_secrets_operator_artifact, external_secrets_operator.chart),
        external_secrets_crds_kustomization,
        cert_manager_kustomization,
    )
    crossplane_opentofu_provider_artifact = artifact(
        crossplane.OPENTOFU_PROVIDER_KUSTOMIZATION_NAME, crossplane.OPENTOFU_PROVIDER_OUTPUT_DIR
    )
    crossplane_opentofu_provider_kustomization = crossplane.opentofu_provider(
        flux_chart,
        write_directory(
            root,
            crossplane_opentofu_provider_artifact,
            functools.partial(
                crossplane.opentofu_provider_chart,
                kubernetes_identities=(
                    gitlab_flux.KUBERNETES_IDENTITY,
                    gitlab_spike_flux.KUBERNETES_IDENTITY,
                    sso_providers.KUBERNETES_IDENTITY,
                    agent_machine_access.KUBERNETES_IDENTITY,
                    forgejo_images.KUBERNETES_IDENTITY,
                    gatus_sso.KUBERNETES_IDENTITY,
                    forgejo_claude.KUBERNETES_IDENTITY,
                    forgejo_crossplane_roots.HAKU_STATE_IDENTITY,
                    forgejo_crossplane_roots.BUDGET_LEDGER_IDENTITY,
                    forgejo_crossplane_roots.CPAP_DATA_IDENTITY,
                    "opentofu-thrive-scrape",
                    forgejo_crossplane_roots.FINANCE_AGENT_IDENTITY,
                    forgejo_crossplane_roots.AGENTYDRAGON_REPOS_IDENTITY,
                    alloy_otlp_bearer_token.KUBERNETES_IDENTITY,
                    github_branch_protection.KUBERNETES_IDENTITY,
                    github_secrets_sync_workspace.KUBERNETES_IDENTITY,
                    flux_webhook_token.KUBERNETES_IDENTITY,
                    cdviz_github_webhook.KUBERNETES_IDENTITY,
                ),
            ),
        ),
        crossplane_kustomization,
    )
    clickhouse_artifact = artifact("clickhouse", clickhouse_installation.OUTPUT_DIR)
    clickhouse_kustomization = clickhouse_installation.clickhouse(
        flux_chart,
        write_directory(
            root, clickhouse_artifact, *clickhouse_installation.CHARTS, siblings=clickhouse_installation.SOPS_FILES
        ),
        clickhouse_operator_kustomization,
        external_secrets_operator_kustomization,
    )
    budget_namespace_artifact = artifact("budget-namespace", forgejo_budget_namespace.OUTPUT_DIR)
    forgejo_budget_namespace.budget_namespace(
        flux_chart,
        write_directory(
            root,
            budget_namespace_artifact,
            forgejo_budget_namespace.chart,
            forgejo_budget_namespace.git_credentials_chart,
        ),
        external_secrets_operator_kustomization,
    )
    external_secrets_config_artifact = artifact("external-secrets-config", external_secrets_config.OUTPUT_DIR)
    external_secrets_config_kustomization = flux.flux_kustomization(
        flux_chart,
        external_secrets_config.NAME,
        write_directory(root, external_secrets_config_artifact, external_secrets_config.chart),
        interval="10m0s",
        retry_interval="30s",
        timeout="5m0s",
        depends_on=[flux.flux_kustomization_depends_on(external_secrets_operator_kustomization)],
    )
    gateway_artifact = artifact("gateway", gateway.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        "gateway",
        write_directory(root, gateway_artifact, functools.partial(gateway.chart, mesh=mesh)),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(kyverno_kustomization),
    )
    tofu_controller_artifact = artifact("tofu-controller", tofu_controller_release.OUTPUT_DIR)
    tofu_controller_kustomization = flux.flux_kustomization(
        flux_chart,
        tofu_controller_release.NAME,
        write_directory(root, tofu_controller_artifact, tofu_controller_release.chart),
        interval="10m0s",
        timeout="10m0s",
        depends_on=flux.flux_kustomization_depends_on_many(
            kyverno_kustomization, flux_image_automation_ghcr_kustomization
        ),
    )
    tofu_controller_vpa_artifact = artifact(tofu_controller_release.VPA_NAME, tofu_controller_release.VPA_OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        tofu_controller_release.VPA_NAME,
        write_directory(root, tofu_controller_vpa_artifact, tofu_controller_release.vpa_chart),
        depends_on=flux.flux_kustomization_depends_on_many(vpa_kustomization, tofu_controller_kustomization),
    )
    monitoring_home_switch_artifact = artifact("monitoring-home-switch", monitoring_home_switch.OUTPUT_DIR)
    home_switch_module = terraform.gitops_module(monitoring_home_switch.NAME)
    monitoring_home_switch_kustomization = flux.flux_kustomization(
        flux_chart,
        "monitoring-home-switch",
        write_directory(
            root,
            monitoring_home_switch_artifact,
            functools.partial(
                monitoring_home_switch.chart,
                module=home_switch_module,
                agentplane_ssh_public_key=ssh_config.switch_agent_public_key,
            ),
            siblings=[monitoring_home_switch.TOFU_PASSWORD_FILE],
        ),
        # Health-checks the Terraform too, so a plan awaiting approval also shows as this
        # Kustomization not Ready.
        timeout="10m",
        depends_on=flux.flux_kustomization_depends_on_many(
            cert_manager_kustomization, external_secrets_operator_kustomization, tofu_controller_kustomization
        ),
    )
    monitoring_mktxp_artifact = artifact("monitoring-mktxp", monitoring_mktxp.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        f"{monitoring_namespace.NAMESPACE}-{monitoring_mktxp.NAME}",
        write_directory(
            root,
            monitoring_mktxp_artifact,
            monitoring_mktxp.chart,
            config_map_generator=monitoring_mktxp.write_config_maps(root),
        ),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            # ExternalSecret, ClusterSecretStore
            external_secrets_operator_kustomization,
            # ServiceMonitor
            monitoring_crds_kustomization,
            # The `monitoring` user's password
            monitoring_home_switch_kustomization,
        ),
        description="Home MikroTik switch metrics: per-port traffic, errors, link state, health.",
    )
    volsync_artifact = artifact("volsync", volsync.OUTPUT_DIR)
    volsync_kustomization = volsync.volsync(
        flux_chart, write_directory(root, volsync_artifact, volsync.chart), monitoring_crds_kustomization
    )
    agent_shared_rbac_artifact = artifact("agent-shared-rbac", agent_shared_rbac.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        agent_shared_rbac.NAME,
        write_directory(root, agent_shared_rbac_artifact, agent_shared_rbac.chart),
        retry_interval=None,
        wait=None,
        timeout="2m",
        depends_on=flux.flux_kustomization_depends_on_many(claude_rbac_kustomization),
        description=(
            "Cluster-scoped agent RBAC (ClusterRoleBindings) + flux-system "
            "RoleBindings only. Namespace-scoped RoleBindings live in per-service "
            "agent-rbac/ directories."
        ),
    )
    external_creds_artifact = artifact("external-creds", external_creds.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        "external-creds",
        write_directory(
            root,
            external_creds_artifact,
            external_creds.chart,
            siblings=[credential.secret_file for credential in external_creds.CREDENTIALS],
        ),
        retry_interval=None,
        wait=None,
        timeout="5m",
    )
    goldilocks_artifact = artifact("goldilocks", goldilocks.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        goldilocks.NAME,
        write_directory(root, goldilocks_artifact, goldilocks.chart),
        timeout="5m",
        # Kyverno's failurePolicy: Fail webhooks admit the Namespace.
        depends_on=[flux.flux_kustomization_depends_on(kyverno_kustomization)],
    )
    clickhouse_schema_artifact = artifact("clickhouse-schema", clickhouse_schema.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        clickhouse_schema.NAME,
        write_directory(
            root,
            clickhouse_schema_artifact,
            clickhouse_schema.chart,
            config_map_generator=[clickhouse_schema.write_config_map(root)],
        ),
        timeout="20m",
        # bootstrap-never-converges: the Job's 20m deadline runs from apply and Flux never recreates it.
        depends_on=[flux.flux_kustomization_depends_on(clickhouse_kustomization)],
    )
    cert_manager_environment_artifact = artifact("cert-manager-environment", cert_manager_environment.OUTPUT_DIR)
    cert_manager_environment_kustomization = flux.flux_kustomization(
        flux_chart,
        cert_manager_environment.NAME,
        write_directory(
            root,
            cert_manager_environment_artifact,
            cert_manager_environment.chart,
            cert_manager_config.issuers_chart,
            cert_manager_config.chart,
            cert_manager_cluster_ca.chart,
        ),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            cert_manager_kustomization, cert_manager_trust_kustomization, external_secrets_operator_kustomization
        ),
    )
    tofu_state_db_artifact = artifact("tofu-state-db", tofu_state.OUTPUT_DIR)
    tofu_state_db_kustomization = tofu_state.tofu_state_db(
        flux_chart,
        write_directory(root, tofu_state_db_artifact, tofu_state.chart, siblings=[tofu_state.CREDENTIALS_FILE]),
        cnpg_kustomization,
        seaweedfs_operator_kustomization,
    )
    mcp_oauth_state_artifact = artifact("mcp-oauth-state", mcp_oauth_state.OUTPUT_DIR)
    mcp_oauth_state_kustomization = mcp_oauth_state.mcp_oauth_state_db(
        flux_chart,
        write_directory(root, mcp_oauth_state_artifact, mcp_oauth_state.chart),
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        monitoring_crds_kustomization,
        kyverno_kustomization,
        seaweedfs_operator_kustomization,
    )
    website_artifact = artifact("website", website.OUTPUT_DIR, website.PINS_DIR)
    flux.flux_kustomization(
        flux_chart,
        website_artifact.name,
        write_directory(root, website_artifact, website.chart, include_copied_components=True),
        timeout="5m",
        # Kyverno's failurePolicy: Fail webhooks admit the Deployment and HTTPRoute.
        depends_on=flux.flux_kustomization_depends_on_many(
            external_secrets_operator_kustomization, kyverno_kustomization
        ),
    )
    proxmox_proxy_artifact = artifact("proxmox-proxy", proxmox_proxy.OUTPUT_DIR)
    proxmox_proxy_kustomization = flux.flux_kustomization(
        flux_chart,
        proxmox_proxy.NAME,
        write_directory(
            root, proxmox_proxy_artifact, proxmox_proxy.chart, config_map_generator=[proxmox_proxy.config_map(mesh)]
        ),
        suspend=False,
        timeout="5m",
        # Kyverno's failurePolicy: Fail webhooks admit the Deployment.
        depends_on=[flux.flux_kustomization_depends_on(kyverno_kustomization)],
    )
    kube_system_artifact = artifact("kube-system", kube_system.OUTPUT_DIR)
    kube_system.kube_system(
        flux_chart,
        write_directory(root, kube_system_artifact, kube_system.chart, hubble_ui.chart),
        kyverno_kustomization,
    )
    docker_ci_artifact = artifact("docker-ci", f"{PARKED_ROOT}/docker-ci")
    parked_flux_kustomizations.docker_ci(
        flux_chart, docker_ci_artifact, claude_rbac_kustomization, cert_manager_kustomization, kyverno_kustomization
    )
    atuin_artifact = artifact("atuin", atuin_server.OUTPUT_DIR)
    atuin_kustomization = atuin_server.atuin(
        flux_chart,
        write_directory(root, atuin_artifact, atuin_server.chart),
        cnpg_kustomization,
        seaweedfs_operator_kustomization,
    )
    authentik_artifact = artifact("authentik", f"{HAND_WRITTEN_ROOT}/authentik")
    authentik_kustomization = authentik_flux_kustomizations.authentik(
        flux_chart, authentik_artifact, cnpg_kustomization, monitoring_crds_kustomization
    )
    gaffer_private_source_flux_kustomizations.gaffer_private_bridge(flux_chart, kyverno_kustomization)
    dns_automation_artifact = artifact("dns-automation", dns_automation.OUTPUT_DIR)
    dns_automation_kustomization = flux.flux_kustomization(
        flux_chart,
        dns_automation.NAME,
        write_directory(root, dns_automation_artifact, dns_automation.chart),
        depends_on=flux.flux_kustomization_depends_on_many(external_secrets_operator_kustomization),
        description="Make Route 53 credentials available to the Crossplane domain delegation Workspace.",
    )
    route53_domain_delegation_artifact = artifact(route53_domain_delegation.NAME, route53_domain_delegation.OUTPUT_DIR)
    opentofu.workspace_kustomization(
        flux_chart,
        route53_domain_delegation.NAME,
        write_directory(root, route53_domain_delegation_artifact, route53_domain_delegation.chart),
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            dns_automation_kustomization,
        ],
        timeout="10m",
        description="Manage Route 53 domain registration and nameserver delegation using the existing dns_records state.",
    )
    external_dns_artifact = artifact("external-dns", external_dns.OUTPUT_DIR)
    external_dns_kustomization = flux.flux_kustomization(
        flux_chart,
        external_dns.NAME,
        write_directory(root, external_dns_artifact, external_dns.chart),
        timeout="5m",
        depends_on=[flux.flux_kustomization_depends_on(external_secrets_operator_kustomization)],
    )
    external_dns_records_artifact = artifact("external-dns-records", external_dns.RECORDS_OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        f"{external_dns.NAME}-records",
        write_directory(root, external_dns_records_artifact, functools.partial(external_dns.records_chart, mesh=mesh)),
        depends_on=[flux.flux_kustomization_depends_on(external_dns_kustomization)],
    )
    infra_drift_app = App()
    infra_drift_chart = drift_watch.chart(infra_drift_app)
    infra_drift_artifact = artifact("infra-drift", drift_watch.OUTPUT_DIR)
    drift_watch.infra_drift(
        flux_chart,
        write_directory(root, infra_drift_artifact, app=infra_drift_app),
        tofu_controller_kustomization,
        health_checks=flux.health_checks(infra_drift_chart, ["Terraform"]),
    )
    alloy_otlp_bearer_artifact = artifact("alloy-otlp-bearer", alloy_otlp_bearer.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        alloy_otlp_bearer.NAME,
        write_directory(
            root, alloy_otlp_bearer_artifact, alloy_otlp_bearer.chart, siblings=[f"{alloy_otlp_bearer.NAME}.sops.yaml"]
        ),
        retry_interval=None,
        wait=None,
        timeout="2m",
        # ExternalSecret CRD and ESO's failurePolicy: Fail webhook
        depends_on=flux.flux_kustomization_depends_on_many(external_secrets_operator_kustomization),
    )
    github_secrets_sync_secrets_app = App()
    github_secrets_sync_secrets_chart = github_secrets_sync_secrets.chart(github_secrets_sync_secrets_app)
    github_secrets_sync_secrets_artifact = artifact(
        "github-secrets-sync-secrets", github_secrets_sync_secrets.OUTPUT_DIR
    )
    github_secrets_sync_secrets_kustomization = github_secrets_sync_secrets.github_secrets_sync_secrets(
        flux_chart,
        write_directory(
            root,
            github_secrets_sync_secrets_artifact,
            app=github_secrets_sync_secrets_app,
            siblings=["ci-age-key.sops.yaml"],
        ),
        external_secrets_operator_kustomization,
        health_checks=flux.health_checks(github_secrets_sync_secrets_chart, ["ExternalSecret"]),
    )
    ntfy_artifact = artifact("ntfy", ntfy.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        ntfy.NAME,
        write_directory(root, ntfy_artifact, ntfy.chart, siblings=["credentials.sops.yaml"]),
        description="Self-hosted ntfy for Android and cluster alert notifications.",
        timeout="10m",
        depends_on=flux.flux_kustomization_depends_on_many(
            cnpg_kustomization,
            external_secrets_operator_kustomization,
            monitoring_crds_kustomization,
            # Kyverno's failurePolicy: Fail webhooks admit the Deployment and HTTPRoute.
            kyverno_kustomization,
            seaweedfs_operator_kustomization,
        ),
    )
    checkpoint_artifact = artifact(tabby.STAGING_NAMESPACE, f"{GENERATED_ROOT}/{tabby.STAGING_NAMESPACE}")
    checkpoints = flux.flux_kustomization(
        flux_chart,
        tabby.STAGING_NAMESPACE,
        write_directory(root, checkpoint_artifact, tabby.checkpoint_chart),
        timeout="2h",
        deletion_policy=KustomizationSpecDeletionPolicy.ORPHAN,
        depends_on=flux.flux_kustomization_depends_on_many(kyverno_kustomization),
    )
    ollama_app_artifact = artifact("ollama-app", ollama_app.OUTPUT_DIR, ollama_app.PINS_DIR)
    ollama_kustomization = ollama_app.ollama(
        flux_chart,
        # No `namespace=`: that transformer would also rewrite the RoleBinding's `claude-sandbox` subject.
        write_directory(root, ollama_app_artifact, ollama_app.chart, include_copied_components=True),
        external_secrets_operator_kustomization,
        kyverno_kustomization,
        monitoring_crds_kustomization,
        checkpoints,
    )
    seaweedfs_cluster_artifact = artifact("seaweedfs-cluster", seaweedfs_cluster.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        "seaweedfs-cluster",
        seaweedfs_cluster_artifact,
        retry_interval=None,
        suspend=False,
        decryption=flux.SOPS_DECRYPTION,
        depends_on=flux.flux_kustomization_depends_on_many(
            seaweedfs_operator_kustomization, cnpg_kustomization, external_secrets_operator_kustomization
        ),
        wait=False,
        timeout="5m",
    )
    atuin_user_provisioner_artifact = artifact("atuin-user-provisioner", atuin_user_provisioner.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        atuin_user_provisioner.NAME,
        write_directory(root, atuin_user_provisioner_artifact, atuin_user_provisioner.chart),
        retry_interval=None,
        wait=None,
        depends_on=flux.flux_kustomization_depends_on_many(atuin_kustomization, user_agentydragon_kustomization),
    )
    authentik_tf_artifact = artifact(authentik_tf.NAME, authentik_tf.OUTPUT_DIR)
    sso_providers_artifact = artifact(sso_providers.WORKSPACE_NAME, sso_providers.OUTPUT_DIR)
    sso_providers_kustomization = opentofu.workspace_kustomization(
        flux_chart,
        sso_providers.WORKSPACE_NAME,
        write_directory(root, sso_providers_artifact, sso_providers.chart),
        authentik_tf_artifact,
        depends_on=[crossplane_opentofu_provider_kustomization, tofu_state_db_kustomization, authentik_kustomization],
    )
    agent_machine_access_artifact = artifact(agent_machine_access.WORKSPACE_NAME, agent_machine_access.OUTPUT_DIR)
    opentofu.workspace_kustomization(
        flux_chart,
        agent_machine_access.WORKSPACE_NAME,
        write_directory(root, agent_machine_access_artifact, agent_machine_access.chart),
        authentik_tf_artifact,
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            sso_providers_kustomization,
        ],
    )
    gatus_sso_artifact = artifact(gatus_sso.NAME, gatus_sso.OUTPUT_DIR)
    opentofu.workspace_kustomization(
        flux_chart,
        gatus_sso.NAME,
        write_directory(root, gatus_sso_artifact, gatus_sso.chart),
        authentik_tf_artifact,
        depends_on=[crossplane_opentofu_provider_kustomization, tofu_state_db_kustomization],
        timeout="10m",
    )
    alloy_otlp_bearer_token_artifact = artifact(alloy_otlp_bearer_token.NAME, alloy_otlp_bearer_token.OUTPUT_DIR)
    opentofu.workspace_kustomization(
        flux_chart,
        alloy_otlp_bearer_token.NAME,
        write_directory(root, alloy_otlp_bearer_token_artifact, alloy_otlp_bearer_token.chart),
        authentik_tf_artifact,
        depends_on=[crossplane_opentofu_provider_kustomization, tofu_state_db_kustomization],
        timeout="10m",
    )
    github_tf_artifact = artifact(github_tf.NAME, github_tf.OUTPUT_DIR)
    forgejo_gitops_artifact = artifact(forgejo_gitops_modules.NAME, forgejo_gitops_modules.OUTPUT_DIR)
    forgejo_claude_artifact = artifact(forgejo_claude.NAME, forgejo_claude.OUTPUT_DIR)
    forgejo_claude_kustomization = opentofu.workspace_kustomization(
        flux_chart,
        forgejo_claude.NAME,
        write_directory(root, forgejo_claude_artifact, forgejo_claude.chart),
        forgejo_gitops_artifact,
        depends_on=[crossplane_opentofu_provider_kustomization, tofu_state_db_kustomization],
        timeout="10m",
    )
    forgejo_haku_state_artifact = artifact(
        forgejo_crossplane_roots.HAKU_STATE_NAME, forgejo_crossplane_roots.output_dir("haku-state")
    )
    forgejo_haku_state_kustomization = opentofu.workspace_kustomization(
        flux_chart,
        forgejo_crossplane_roots.HAKU_STATE_NAME,
        write_directory(root, forgejo_haku_state_artifact, forgejo_crossplane_roots.haku_state_chart),
        forgejo_gitops_artifact,
        timeout="10m",
        description="Manage the haku-state Forgejo root with its existing OpenTofu state.",
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            forgejo_claude_kustomization,
        ],
    )
    forgejo_budget_ledger_artifact = artifact(
        forgejo_crossplane_roots.BUDGET_LEDGER_NAME, forgejo_crossplane_roots.output_dir("budget-ledger")
    )
    opentofu.workspace_kustomization(
        flux_chart,
        forgejo_crossplane_roots.BUDGET_LEDGER_NAME,
        write_directory(root, forgejo_budget_ledger_artifact, forgejo_crossplane_roots.budget_ledger_chart),
        forgejo_gitops_artifact,
        timeout="10m",
        description="Manage the budget-ledger Forgejo root with its existing OpenTofu state.",
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            forgejo_haku_state_kustomization,
        ],
    )
    forgejo_cpap_data_artifact = artifact(
        forgejo_crossplane_roots.CPAP_DATA_NAME, forgejo_crossplane_roots.output_dir("cpap-data")
    )
    opentofu.workspace_kustomization(
        flux_chart,
        forgejo_crossplane_roots.CPAP_DATA_NAME,
        write_directory(root, forgejo_cpap_data_artifact, forgejo_crossplane_roots.cpap_data_chart),
        forgejo_gitops_artifact,
        timeout="10m",
        description="Manage the cpap-data Forgejo root with its existing OpenTofu state.",
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            forgejo_haku_state_kustomization,
        ],
    )
    forgejo_finance_agent_artifact = artifact(
        forgejo_crossplane_roots.FINANCE_AGENT_NAME, forgejo_crossplane_roots.output_dir("finance-agent")
    )
    opentofu.workspace_kustomization(
        flux_chart,
        forgejo_crossplane_roots.FINANCE_AGENT_NAME,
        write_directory(root, forgejo_finance_agent_artifact, forgejo_crossplane_roots.finance_agent_chart),
        forgejo_gitops_artifact,
        timeout="10m",
        description="Manage the finance-agent Forgejo root with its existing OpenTofu state.",
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            forgejo_haku_state_kustomization,
        ],
    )
    forgejo_agentydragon_repos_artifact = artifact(
        forgejo_crossplane_roots.AGENTYDRAGON_REPOS_NAME,
        forgejo_crossplane_roots.output_dir("forgejo-agentydragon-repos"),
    )
    opentofu.workspace_kustomization(
        flux_chart,
        forgejo_crossplane_roots.AGENTYDRAGON_REPOS_NAME,
        write_directory(root, forgejo_agentydragon_repos_artifact, forgejo_crossplane_roots.agentydragon_repos_chart),
        forgejo_gitops_artifact,
        timeout="10m",
        description="Manage the forgejo-agentydragon-repos Forgejo root with its existing OpenTofu state.",
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            forgejo_haku_state_kustomization,
        ],
    )
    crossplane_forgejo_agentydragon_artifact = artifact(
        crossplane_forgejo_agentydragon.NAME, crossplane_forgejo_agentydragon.OUTPUT_DIR
    )
    opentofu.workspace_kustomization(
        flux_chart,
        crossplane_forgejo_agentydragon.NAME,
        write_directory(root, crossplane_forgejo_agentydragon_artifact, crossplane_forgejo_agentydragon.chart),
        depends_on=[crossplane_opentofu_provider_kustomization, tofu_state_db_kustomization],
        timeout="10m",
        description="Manage Forgejo SSH keys with their existing OpenTofu state.",
    )
    monitoring_stack_app = App()
    monitoring_stack_chart = monitoring_stack.chart(monitoring_stack_app)
    monitoring_stack_artifact = artifact("monitoring-stack", monitoring_stack.OUTPUT_DIR)
    monitoring_stack_kustomization = monitoring_stack.monitoring_stack(
        flux_chart,
        # The SOPS sibling turns on Flux decryption.
        write_directory(
            root, monitoring_stack_artifact, app=monitoring_stack_app, siblings=["grafana-admin-password.sops.yaml"]
        ),
        monitoring_namespace_kustomization,
        monitoring_crds_kustomization,
        kyverno_kustomization,
        health_checks=flux.health_checks(monitoring_stack_chart, ["HelmRelease"]),
    )
    claude_sandbox_secrets_artifact = artifact("claude-sandbox-secrets", claude_sandbox_secrets.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        claude_sandbox_secrets.NAME,
        write_directory(
            root,
            claude_sandbox_secrets_artifact,
            claude_sandbox_secrets.chart,
            siblings=claude_sandbox_secrets.SOPS_FILES,
        ),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            claude_rbac_kustomization, external_secrets_operator_kustomization
        ),
    )
    haku_openclaw_spike_backup_artifact = artifact("haku-openclaw-spike-backup", haku_openclaw_spike_backup.OUTPUT_DIR)
    # The retained Restic recovery package is reproducible and is not a Flux artifact.
    repository_sops = copy_source_file(
        root, haku_openclaw_spike_backup.OUTPUT_DIR, f"{haku_openclaw_spike_backup.OUTPUT_DIR}/repository.sops.yaml"
    )
    write_directory(
        root, haku_openclaw_spike_backup_artifact, haku_openclaw_spike_backup.chart, siblings=[repository_sops]
    )
    copy_source_file(root, haku_openclaw_spike_backup.OUTPUT_DIR, f"{haku_openclaw_spike_backup.OUTPUT_DIR}/README.md")
    authentik_db_backups_artifact = artifact("authentik-db-backups", authentik_db_backups.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        authentik_db_backups.NAME,
        write_directory(root, authentik_db_backups_artifact, authentik_db_backups.chart),
        timeout="15m",
        depends_on=flux.flux_kustomization_depends_on_many(cnpg_kustomization, seaweedfs_operator_kustomization),
        description="Creates the Authentik CNPG backup schedule and its SeaweedFS storage.",
    )
    agentplane_staging_db_backups_artifact = artifact(
        "agentplane-staging-db-backups", agentplane_staging_db_backups.OUTPUT_DIR
    )
    flux.flux_kustomization(
        flux_chart,
        agentplane_staging_db_backups.NAME,
        write_directory(root, agentplane_staging_db_backups_artifact, agentplane_staging_db_backups.chart),
        timeout="15m",
        depends_on=flux.flux_kustomization_depends_on_many(cnpg_kustomization, seaweedfs_operator_kustomization),
        description="Creates the agentplane staging CNPG backup schedule and its SeaweedFS storage.",
    )
    loki_app = App()
    loki_chart = loki.chart(loki_app)
    monitoring_loki_artifact = artifact("monitoring-loki", loki.OUTPUT_DIR)
    loki_kustomization = loki.loki(
        flux_chart,
        write_directory(root, monitoring_loki_artifact, app=loki_app),
        seaweedfs_operator_kustomization,
        monitoring_crds_kustomization,
        health_checks=flux.health_checks(loki_chart, ["HelmRelease", "Bucket", "S3Credentials"]),
    )
    mimir_app = App()
    mimir_chart = mimir.chart(mimir_app)
    monitoring_mimir_artifact = artifact("monitoring-mimir", mimir.OUTPUT_DIR)
    monitoring_mimir_kustomization = mimir.mimir(
        flux_chart,
        write_directory(root, monitoring_mimir_artifact, app=mimir_app),
        monitoring_crds_kustomization,
        seaweedfs_operator_kustomization,
        health_checks=flux.health_checks(mimir_chart, ["Bucket", "S3Credentials", "HelmRelease"]),
    )
    tempo_app = App()
    tempo_chart = tempo.chart(tempo_app)
    monitoring_tempo_artifact = artifact("monitoring-tempo", tempo.OUTPUT_DIR)
    tempo.tempo(
        flux_chart,
        write_directory(root, monitoring_tempo_artifact, app=tempo_app),
        monitoring_crds_kustomization,
        seaweedfs_operator_kustomization,
        health_checks=flux.health_checks(tempo_chart, ["Bucket", "S3Credentials", "HelmRelease"]),
    )
    seaweedfs_drivefs_artifacts_bucket_artifact = artifact(
        "seaweedfs-drivefs-artifacts-bucket", seaweedfs_drivefs_artifacts_bucket.OUTPUT_DIR
    )
    seaweedfs_drivefs_artifacts_bucket.seaweedfs_drivefs_artifacts_bucket(
        flux_chart,
        write_directory(root, seaweedfs_drivefs_artifacts_bucket_artifact, seaweedfs_drivefs_artifacts_bucket.chart),
        seaweedfs_operator_kustomization,
    )
    seaweedfs_external_credentials_artifact = artifact(
        "seaweedfs-external-credentials", seaweedfs_external_credentials.OUTPUT_DIR
    )
    flux.flux_kustomization(
        flux_chart,
        seaweedfs_external_credentials_artifact.name,
        write_directory(
            root,
            seaweedfs_external_credentials_artifact,
            seaweedfs_external_credentials.chart,
            siblings=["claude-reader-credentials.sops.yaml", "drivefs-artifacts-credentials.sops.yaml"],
        ),
        depends_on=[flux.flux_kustomization_depends_on(seaweedfs_operator_kustomization)],
        timeout="5m",
        description="Externally managed SeaweedFS S3 credential source Secrets and grants.",
    )
    seaweedfs_loom_gym_bucket_artifact = artifact("seaweedfs-loom-gym-bucket", seaweedfs_loom_gym_bucket.OUTPUT_DIR)
    seaweedfs_loom_gym_bucket.seaweedfs_loom_gym_bucket(
        flux_chart,
        write_directory(root, seaweedfs_loom_gym_bucket_artifact, seaweedfs_loom_gym_bucket.chart),
        seaweedfs_operator_kustomization,
    )
    seaweedfs_pr_visuals_bucket_artifact = artifact(
        "seaweedfs-pr-visuals-bucket", seaweedfs_pr_visuals_bucket.OUTPUT_DIR
    )
    seaweedfs_pr_visuals_bucket_kustomization = seaweedfs_pr_visuals_bucket.seaweedfs_pr_visuals_bucket(
        flux_chart,
        write_directory(root, seaweedfs_pr_visuals_bucket_artifact, seaweedfs_pr_visuals_bucket.chart),
        seaweedfs_operator_kustomization,
    )
    seaweedfs_csi_artifact = artifact("seaweedfs-csi", seaweedfs_csi.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        seaweedfs_csi.NAME,
        write_directory(root, seaweedfs_csi_artifact, seaweedfs_csi.chart),
        timeout="10m",
    )
    kubectl_passthrough_mcp_artifact = artifact("kubectl-passthrough-mcp", kubectl_passthrough_mcp.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        kubectl_passthrough_mcp.NAME,
        write_directory(root, kubectl_passthrough_mcp_artifact, kubectl_passthrough_mcp.chart),
        suspend=False,
        timeout="5m",
    )
    forgejo_artifact = artifact("forgejo", f"{HAND_WRITTEN_ROOT}/forgejo")
    forgejo_kustomization = forgejo_flux_kustomizations.forgejo(
        flux_chart,
        write_directory(
            root,
            forgejo_artifact,
            forgejo_namespace.chart,
            forgejo_db.chart,
            forgejo_cache.chart,
            forgejo_app.chart,
            siblings=[
                "forgejo-db-ssd-creds.sops.yaml",
                "forgejo-admin-password.sops.yaml",
                "forgejo-secret-key.sops.yaml",
            ],
        ),
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        seaweedfs_operator_kustomization,
        monitoring_crds_kustomization,
        valkey_kustomization,
    )
    gitlab_dependencies_artifact = artifact("gitlab-dependencies", gitlab_dependencies.OUTPUT_DIR)
    gitlab_dependencies_kustomization = gitlab_flux.dependencies(
        flux_chart,
        write_directory(
            root, gitlab_dependencies_artifact, gitlab_bootstrap.namespace_chart, gitlab_dependencies.chart
        ),
        external_secrets_operator_kustomization,
        cnpg_kustomization,
        seaweedfs_operator_kustomization,
        valkey_kustomization,
        piraeus_cluster_kustomization,
    )
    gitlab_app_artifact = artifact(gitlab_app.NAME, gitlab_app.OUTPUT_DIR)
    gitlab_app_kustomization = gitlab_flux.app(
        flux_chart,
        write_directory(root, gitlab_app_artifact, gitlab_app.chart),
        gitlab_dependencies_kustomization,
        sso_providers_kustomization,
    )
    gitlab_bootstrap_artifact = artifact(gitlab_bootstrap.NAME, gitlab_bootstrap.OUTPUT_DIR)
    gitlab_bootstrap_kustomization = flux.flux_kustomization(
        flux_chart,
        "gitlab-bootstrap",
        write_directory(root, gitlab_bootstrap_artifact, gitlab_bootstrap.chart),
        timeout="15m",
        depends_on=flux.flux_kustomization_depends_on_many(gitlab_app_kustomization),
    )
    gitlab_gitops_artifact = artifact(gitlab_flux.GITOPS_NAME, gitlab_flux.GITOPS_DIR)
    gitlab_gitops_kustomization = gitlab_flux.gitops(
        flux_chart,
        write_directory(root, gitlab_gitops_artifact, gitlab_flux.gitops_chart),
        gitlab_bootstrap_kustomization,
        crossplane_opentofu_provider_kustomization,
    )
    gitlab_integrations_artifact = artifact(gitlab_flux.INTEGRATIONS_NAME, gitlab_flux.INTEGRATIONS_DIR)
    gitlab_integrations_app = App()
    gitlab_runner_chart = gitlab_runner.chart(gitlab_integrations_app)
    flux.flux_kustomization(
        flux_chart,
        gitlab_flux.INTEGRATIONS_NAME,
        write_directory(root, gitlab_integrations_artifact, gitlab_delivery.chart, app=gitlab_integrations_app),
        timeout="10m",
        # The source and demo cannot become ready before the manual seed and first image.
        wait=False,
        health_checks=flux.health_checks(gitlab_runner_chart, ["HelmRelease"]),
        depends_on=flux.flux_kustomization_depends_on_many(gitlab_gitops_kustomization),
    )
    gitlab_spike_dependencies_artifact = artifact("gitlab-spike-dependencies", gitlab_spike_dependencies.OUTPUT_DIR)
    gitlab_spike_dependencies_kustomization = gitlab_spike_flux.dependencies(
        flux_chart,
        write_directory(
            root,
            gitlab_spike_dependencies_artifact,
            gitlab_spike_bootstrap.namespace_chart,
            gitlab_spike_dependencies.chart,
        ),
        external_secrets_operator_kustomization,
        cnpg_kustomization,
        seaweedfs_operator_kustomization,
        valkey_kustomization,
        piraeus_cluster_kustomization,
    )
    gitlab_spike_app_artifact = artifact(gitlab_spike_app.NAME, gitlab_spike_app.OUTPUT_DIR)
    gitlab_spike_app_kustomization = gitlab_spike_flux.app(
        flux_chart,
        write_directory(root, gitlab_spike_app_artifact, gitlab_spike_app.chart),
        gitlab_spike_dependencies_kustomization,
        sso_providers_kustomization,
    )
    gitlab_spike_bootstrap_artifact = artifact(gitlab_spike_bootstrap.NAME, gitlab_spike_bootstrap.OUTPUT_DIR)
    gitlab_spike_bootstrap_kustomization = flux.flux_kustomization(
        flux_chart,
        "gitlab-spike-bootstrap",
        write_directory(root, gitlab_spike_bootstrap_artifact, gitlab_spike_bootstrap.chart),
        timeout="15m",
        depends_on=flux.flux_kustomization_depends_on_many(gitlab_spike_app_kustomization),
    )
    gitlab_spike_gitops_artifact = artifact(gitlab_spike_flux.GITOPS_NAME, gitlab_spike_flux.GITOPS_DIR)
    gitlab_spike_flux.gitops(
        flux_chart,
        write_directory(root, gitlab_spike_gitops_artifact, gitlab_spike_flux.gitops_chart),
        gitlab_spike_bootstrap_kustomization,
        forgejo_kustomization,
        crossplane_opentofu_provider_kustomization,
    )
    matrix_app_artifact = artifact("matrix-app", matrix.OUTPUT_DIR)
    matrix_kustomization = matrix.matrix(
        flux_chart,
        write_directory(root, matrix_app_artifact, matrix.chart, siblings=matrix.SOPS_FILES),
        cnpg_kustomization,
        seaweedfs_operator_kustomization,
    )
    headlamp_app_artifact = artifact("headlamp-app", headlamp.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart, headlamp.NAME, write_directory(root, headlamp_app_artifact, headlamp.chart), timeout="10m"
    )
    grafana_instance_artifact = artifact("grafana-instance", grafana_instance.OUTPUT_DIR)
    grafana_instance.grafana_instance(
        flux_chart,
        write_directory(root, grafana_instance_artifact, grafana_instance.chart),
        grafana_operator_kustomization,
        cnpg_kustomization,
        seaweedfs_operator_kustomization,
    )
    gatus_artifact = artifact("gatus", gatus_app.OUTPUT_DIR)
    gatus_kustomization = gatus_app.gatus(
        flux_chart,
        write_directory(root, gatus_artifact, gatus_app.chart),
        cnpg_kustomization,
        monitoring_crds_kustomization,
        seaweedfs_operator_kustomization,
    )
    langfuse_artifact = artifact("langfuse", langfuse.OUTPUT_DIR)
    langfuse.langfuse(
        flux_chart,
        write_directory(root, langfuse_artifact, langfuse.chart, siblings=["langfuse-secrets.sops.yaml"]),
        cnpg_kustomization,
        valkey_kustomization,
        seaweedfs_operator_kustomization,
    )
    talos_logs_artifact = artifact("vector-talos-logs", talos_logs.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        talos_logs.NAME,
        write_directory(
            root,
            talos_logs_artifact,
            talos_logs.chart,
            namespace=talos_logs.NAMESPACE,
            config_map_generator=[talos_logs.CONFIG_MAP],
        ),
        timeout="2m",
    )
    monitoring_alloy_app = App()
    monitoring_alloy_chart = alloy.chart(monitoring_alloy_app)
    monitoring_alloy_artifact = artifact("monitoring-alloy", alloy.OUTPUT_DIR)
    alloy.alloy(
        flux_chart,
        write_directory(
            root, monitoring_alloy_artifact, app=monitoring_alloy_app, namespace=monitoring_namespace.NAMESPACE
        ),
        monitoring_crds_kustomization,
        health_checks=flux.health_checks(monitoring_alloy_chart, ["HelmRelease"]),
    )
    public_coder_agent_backup_artifact = artifact("public-coder-agent-backup", public_coder_backup.OUTPUT_DIR)
    public_coder_backup.public_coder_agent_backup(
        flux_chart,
        write_directory(
            root, public_coder_agent_backup_artifact, public_coder_backup.chart, siblings=["repository.sops.yaml"]
        ),
        seaweedfs_operator_kustomization,
        external_secrets_operator_kustomization,
        volsync_kustomization,
    )
    session_backup_artifact = artifact("session-backup", session_backup.OUTPUT_DIR)
    session_backup_kustomization = session_backup.session_backup(
        flux_chart,
        write_directory(
            root,
            session_backup_artifact,
            functools.partial(session_backup.chart, importer=session_archive.IMPORTER),
            siblings=["rest-server-auth.sops.yaml"],
        ),
        piraeus_cluster_kustomization,
    )
    oci_cache_artifact = artifact("oci-cache", oci_cache_zot.OUTPUT_DIR)
    oci_cache_kustomization = oci_cache_flux_kustomizations.oci_cache(
        flux_chart, oci_cache_artifact, monitoring_crds_kustomization, piraeus_cluster_kustomization
    )
    seaweedfs_public_s3_artifact = artifact("seaweedfs-public-s3", seaweedfs_public_s3.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        seaweedfs_public_s3_artifact.name,
        write_directory(root, seaweedfs_public_s3_artifact, seaweedfs_public_s3.chart),
        depends_on=flux.flux_kustomization_depends_on_many(
            # S3Identity, S3Credentials, S3Policy and S3PolicyBinding CRDs
            seaweedfs_operator_kustomization,
            # Kyverno's failurePolicy: Fail webhooks admit the Deployment and HTTPRoute.
            kyverno_kustomization,
            # ServiceMonitor.
            monitoring_crds_kustomization,
        ),
        timeout="5m",
    )
    forgejo_images_artifact = artifact("forgejo-images", forgejo_images.OUTPUT_DIR)
    forgejo_images_kustomization = flux.flux_kustomization(
        flux_chart,
        forgejo_images.NAME,
        # The SOPS sibling (the tenant's canonical registry credential) turns on Flux decryption.
        write_directory(root, forgejo_images_artifact, forgejo_images.chart, siblings=["registry-creds.sops.yaml"]),
        timeout="10m",
        depends_on=[flux.flux_kustomization_depends_on(external_secrets_operator_kustomization)],
        description=(
            "ducktape-ci Forgejo registry tenant — shared credential (read by consumers, "
            "including flux-system, via per-namespace ExternalSecrets against "
            "kubernetes-forgejo-images-secret-store) + Crossplane Workspace that "
            "provisions the Forgejo user."
        ),
    )
    crossplane_litellm_provider_artifact = artifact(
        crossplane.LITELLM_PROVIDER_KUSTOMIZATION_NAME, crossplane.LITELLM_PROVIDER_OUTPUT_DIR
    )
    crossplane_provider_kustomization = crossplane.litellm_provider(
        flux_chart,
        write_directory(root, crossplane_litellm_provider_artifact, crossplane.litellm_provider_chart),
        crossplane_kustomization,
        external_secrets_operator_kustomization,
        forgejo_images_kustomization,
    )
    forgejo_images_workspace_artifact = artifact(forgejo_images.WORKSPACE_NAME, forgejo_images.WORKSPACE_DIR)
    opentofu.workspace_kustomization(
        flux_chart,
        forgejo_images.WORKSPACE_NAME,
        write_directory(root, forgejo_images_workspace_artifact, forgejo_images.workspace_chart),
        forgejo_images_artifact,
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            forgejo_images_kustomization,
            forgejo_kustomization,
        ],
    )
    github_branch_protection_artifact = artifact(
        github_branch_protection.WORKSPACE_NAME, github_branch_protection.OUTPUT_DIR
    )
    opentofu.workspace_kustomization(
        flux_chart,
        github_branch_protection.WORKSPACE_NAME,
        write_directory(root, github_branch_protection_artifact, github_branch_protection.chart),
        github_tf_artifact,
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            github_secrets_sync_secrets_kustomization,
        ],
    )
    github_secrets_sync_artifact = artifact(
        github_secrets_sync_workspace.WORKSPACE_NAME, github_secrets_sync_workspace.OUTPUT_DIR
    )
    opentofu.workspace_kustomization(
        flux_chart,
        github_secrets_sync_workspace.WORKSPACE_NAME,
        write_directory(root, github_secrets_sync_artifact, github_secrets_sync_workspace.chart),
        github_tf_artifact,
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            github_secrets_sync_secrets_kustomization,
            forgejo_images_kustomization,
            seaweedfs_pr_visuals_bucket_kustomization,
        ],
    )
    flux_webhook_token_artifact = artifact(flux_webhook_token.WORKSPACE_NAME, flux_webhook_token.OUTPUT_DIR)
    flux_webhook_token_kustomization = opentofu.workspace_kustomization(
        flux_chart,
        flux_webhook_token.WORKSPACE_NAME,
        write_directory(root, flux_webhook_token_artifact, flux_webhook_token.chart),
        github_tf_artifact,
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            github_secrets_sync_secrets_kustomization,
        ],
    )
    flux_webhook_artifact = artifact("flux-webhook", flux_webhook.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        flux_webhook.NAME,
        write_directory(root, flux_webhook_artifact, flux_webhook.chart),
        retry_interval=None,
        wait=None,
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            external_secrets_operator_kustomization,
            # Kyverno's failurePolicy: Fail webhooks admit the HTTPRoute.
            kyverno_kustomization,
            flux_webhook_token_kustomization,
        ),
    )
    cdviz_database_artifact = artifact("cdviz-database", cdviz_database.OUTPUT_DIR)
    cdviz_database_kustomization = cdviz_database.cdviz_database(
        flux_chart,
        write_directory(root, cdviz_database_artifact, cdviz_database.chart),
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        seaweedfs_operator_kustomization,
    )
    cdviz_webhook_artifact = artifact(cdviz_github_webhook.WORKSPACE_NAME, cdviz_github_webhook.OUTPUT_DIR)
    cdviz_webhook_kustomization = opentofu.workspace_kustomization(
        flux_chart,
        cdviz_github_webhook.WORKSPACE_NAME,
        write_directory(root, cdviz_webhook_artifact, cdviz_github_webhook.chart),
        github_tf_artifact,
        depends_on=[
            crossplane_opentofu_provider_kustomization,
            tofu_state_db_kustomization,
            github_secrets_sync_secrets_kustomization,
            cdviz_database_kustomization,
        ],
    )
    cdviz_app_artifact = artifact("cdviz", cdviz_collector.OUTPUT_DIR)
    cdviz_collector.cdviz_app(
        flux_chart,
        write_directory(root, cdviz_app_artifact, cdviz_collector.chart, cdviz_dashboards.chart),
        cdviz_database_kustomization,
        cdviz_webhook_kustomization,
        monitoring_crds_kustomization,
        grafana_operator_kustomization,
    )
    copy_source_file(root, cdviz_collector.OUTPUT_DIR, "cluster/cdk8s/cdviz/LICENSE")
    haku_ci_artifact = artifact("haku-ci", haku_ci_runner.OUTPUT_DIR)
    haku_ci_kustomization = haku_ci_runner.haku_ci(
        flux_chart,
        write_directory(root, haku_ci_artifact, haku_ci_runner.chart),
        keda_kustomization,
        external_secrets_operator_kustomization,
    )
    flux_annotations_app = App()
    flux_annotations_chart = flux_annotations.chart(flux_annotations_app)
    flux_annotations_artifact = artifact("flux-grafana-secrets", flux_annotations.OUTPUT_DIR)
    flux_annotations.flux_annotations(
        flux_chart,
        write_directory(root, flux_annotations_artifact, app=flux_annotations_app),
        grafana_operator_kustomization,
        health_checks=flux.health_checks(flux_annotations_chart, ["GrafanaServiceAccount"]),
    )
    clickhouse_grafana_artifact = artifact("clickhouse-grafana", aiquota_analytics.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        "clickhouse-grafana",
        write_directory(root, clickhouse_grafana_artifact, aiquota_analytics.chart),
        timeout="5m",
        # The GrafanaDashboard and GrafanaDatasource CRDs.
        depends_on=flux.flux_kustomization_depends_on_many(grafana_operator_kustomization),
    )
    agent_box_artifact = artifact("agent-box", f"{PARKED_ROOT}/agent-box")
    parked_flux_kustomizations.agent_box(
        flux_chart,
        agent_box_artifact,
        kubevirt_kustomization,
        external_secrets_operator_kustomization,
        kyverno_kustomization,
    )
    gecko_artifact = artifact("gecko", f"{PARKED_ROOT}/gecko/app")
    parked_flux_kustomizations.gecko(
        flux_chart,
        gecko_artifact,
        gecko_namespace_kustomization,
        kubevirt_kustomization,
        external_secrets_operator_kustomization,
    )
    activitywatch_artifact = artifact("activitywatch", activitywatch_app.OUTPUT_DIR)
    activitywatch_kustomization = flux.flux_kustomization(
        flux_chart,
        "activitywatch",
        write_directory(
            root,
            activitywatch_artifact,
            activitywatch_app.chart,
            siblings=["activitywatch-write-token.sops.yaml", "activitywatch-read-token.sops.yaml"],
            components=["./image-pins"],
            config_map_generator=activitywatch_app.CONFIG_MAPS,
        ),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(external_secrets_operator_kustomization),
    )
    airlock_artifact = artifact("airlock", airlock.OUTPUT_DIR, airlock.PINS_DIR)
    airlock_directory = write_directory(
        root,
        airlock_artifact,
        airlock.chart,
        siblings=airlock.SOPS_FILES,
        include_copied_components=True,
        config_map_generator=[airlock.CONFIG_MAP],
    )
    airlock_kustomization = flux.flux_kustomization(
        flux_chart,
        airlock.NAME,
        airlock_directory,
        suspend=False,
        timeout="5m",
        depends_on=[
            flux.flux_kustomization_depends_on(external_secrets_operator_kustomization),
            flux.flux_kustomization_depends_on(cert_manager_environment_kustomization),
        ],
    )
    authentik_jwt_rotation_artifact = artifact(
        "authentik-jwt-rotation", authentik_jwt_rotation.OUTPUT_DIR, authentik_jwt_rotation.PINS_DIR
    )
    authentik_jwt_rotation.authentik_jwt_rotation(
        flux_chart,
        write_directory(
            root,
            authentik_jwt_rotation_artifact,
            authentik_jwt_rotation.chart,
            include_copied_components=True,
            config_map_generator=[authentik_jwt_rotation.CONFIG_MAP],
        ),
        external_secrets_operator_kustomization,
        cert_manager_environment_kustomization,
    )
    loki_read_proxy_artifact = artifact("loki-read-proxy", loki_read_proxy.OUTPUT_DIR, loki_read_proxy.PINS_DIR)
    flux.flux_kustomization(
        flux_chart,
        loki_read_proxy.NAME,
        write_directory(root, loki_read_proxy_artifact, loki_read_proxy.chart, include_copied_components=True),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(external_secrets_operator_kustomization),
        description="Read-only namespace-filtering Loki query proxy so Haku can read logs for allowlisted namespaces without touching Loki (auth_enabled:false) directly.",
    )
    roaming_node_controller_artifact = artifact(
        "roaming-node-controller", roaming_node_controller.OUTPUT_DIR, roaming_node_controller.PINS_DIR
    )
    flux.flux_kustomization(
        flux_chart,
        roaming_node_controller.NAME,
        write_directory(
            root, roaming_node_controller_artifact, roaming_node_controller.chart, include_copied_components=True
        ),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(external_secrets_operator_kustomization),
        description="Marks roaming laptop nodes out of service while their kubelet is silent, so offline laptops stop blocking DaemonSet rollouts, Helm waits and pod alerts.",
    )
    ducktape_flux.plaid_spend_policy(flux_chart)
    plaid_mcp_artifact = artifact("plaid-mcp", plaid_mcp_component.OUTPUT_DIR)
    plaid_mcp_directory = plaid_mcp_component.write_directory(root, plaid_mcp_artifact)
    plaid_mcp_kustomization = plaid_mcp_component.plaid_mcp(
        flux_chart,
        plaid_mcp_directory,
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        authentik_kustomization,
        seaweedfs_operator_kustomization,
    )
    tana_mcp_artifact = artifact("tana-mcp", tana_mcp.OUTPUT_DIR)
    tana_mcp_kustomization = tana_mcp.tana_mcp(
        flux_chart,
        tana_mcp_artifact,
        external_secrets_operator_kustomization,
        mcp_oauth_state_kustomization,
        monitoring_crds_kustomization,
    )
    cli_proxy_api_artifact = artifact("cli-proxy-api", cli_proxy_api.OUTPUT_DIR)
    cli_proxy_api_kustomization = cli_proxy_api.cli_proxy_api(
        flux_chart,
        write_directory(
            root,
            cli_proxy_api_artifact,
            cli_proxy_api.chart,
            siblings=cli_proxy_api.KEY_FILES,
            components=["./image-pins"],
        ),
        external_secrets_operator_kustomization,
        kyverno_kustomization,
    )
    buildbuddy_kvm_worker_artifact = artifact(buildbuddy_kvm_worker.NAME, buildbuddy_kvm_worker.OUTPUT_DIR)
    buildbuddy_kvm_worker_kustomization = buildbuddy_kvm_worker.buildbuddy_kvm_worker(
        flux_chart,
        write_directory(root, buildbuddy_kvm_worker_artifact, buildbuddy_kvm_worker.chart),
        buildbuddy_executor_kustomization,
        kubevirt_kustomization,
        monitoring_crds_kustomization,
        piraeus_cluster_kustomization,
        external_secrets_operator_kustomization,
    )
    buildbuddy_kvm_autoscaler_artifact = artifact(
        buildbuddy_kvm_worker.AUTOSCALER_NAME, buildbuddy_kvm_worker.AUTOSCALER_OUTPUT_DIR
    )
    flux.flux_kustomization(
        flux_chart,
        buildbuddy_kvm_worker.AUTOSCALER_NAME,
        write_directory(root, buildbuddy_kvm_autoscaler_artifact, buildbuddy_kvm_worker.autoscaler_chart),
        depends_on=flux.flux_kustomization_depends_on_many(
            buildbuddy_kvm_worker_kustomization,
            keda_kustomization,
            monitoring_stack_kustomization,
            monitoring_mimir_kustomization,
        ),
    )
    cpap_sync_artifact = artifact("cpap-sync", cpap_sync.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        cpap_sync.NAME,
        write_directory(
            root,
            cpap_sync_artifact,
            cpap_sync.namespace_chart,
            cpap_sync.chart,
            siblings=[cpap_sync.CARD_SECRET_FILE],
            components=["./image-pins"],
        ),
        timeout="30m",
        depends_on=flux.flux_kustomization_depends_on_many(
            external_secrets_operator_kustomization,
            kubevirt_kustomization,
            monitoring_crds_kustomization,
            cert_manager_environment_kustomization,
        ),
    )
    claude_session_sync_artifact = artifact(
        "claude-session-sync", claude_session_sync.OUTPUT_DIR, claude_session_sync.PINS_DIR
    )
    claude_session_sync.claude_session_sync(
        flux_chart,
        write_directory(root, claude_session_sync_artifact, claude_session_sync.chart, include_copied_components=True),
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        seaweedfs_operator_kustomization,
    )
    attendant_artifact = artifact(attendant.NAME, attendant.OUTPUT_DIR, attendant.PINS_DIR)
    attendant.attendant(
        flux_chart,
        write_directory(root, attendant_artifact, attendant.chart, include_copied_components=True),
        external_secrets_config_kustomization,
        forgejo_images_kustomization,
        piraeus_cluster_kustomization,
    )
    platform_sessions_artifact = artifact("platform-sessions", platform_sessions_app.OUTPUT_DIR)
    platform_sessions_kustomization = platform_sessions_app.platform_sessions(
        flux_chart,
        write_directory(root, platform_sessions_artifact, platform_sessions_app.chart),
        external_secrets_operator_kustomization,
        monitoring_crds_kustomization,
        flux_image_automation_ghcr_kustomization,
    )
    flux_image_automation_forgejo_artifact = artifact(
        "flux-image-automation-forgejo", forgejo_image_automation.OUTPUT_DIR
    )
    forgejo_image_automation_kustomization = forgejo_image_automation.flux_image_automation_forgejo(
        flux_chart,
        write_directory(root, flux_image_automation_forgejo_artifact, forgejo_image_automation.chart),
        flux_image_automation_ghcr_kustomization,
    )
    platform_sessions_remote_artifact = artifact(
        "platform-sessions-remote", platform_sessions_remote.OUTPUT_DIR, platform_sessions_remote.PINS_DIR
    )
    platform_sessions_remote.platform_sessions_remote(
        flux_chart,
        write_directory(
            root,
            platform_sessions_remote_artifact,
            platform_sessions_remote.chart,
            include_copied_components=True,
            config_map_generator=[platform_sessions_remote.CONFIG, platform_sessions_remote.CANARY_CONFIG],
        ),
        platform_sessions_kustomization,
        cert_manager_environment_kustomization,
        forgejo_image_automation_kustomization,
        piraeus_cluster_kustomization,
    )
    session_archive_artifact = artifact(
        session_archive.NAME,
        session_archive.OUTPUT_DIR,
        session_archive.PINS_DIR,
        files={"secrets/shared/session-backup.yaml": session_archive.CREDENTIALS_SOURCE},
    )
    session_archive.archive(
        flux_chart,
        write_directory(
            root,
            session_archive_artifact,
            session_archive.chart,
            include_copied_components=True,
            secret_generator=[session_archive.CREDENTIALS],
        ),
        session_backup_kustomization,
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        forgejo_images_kustomization,
        sso_providers_kustomization,
        forgejo_image_automation_kustomization,
    )
    github_exporter_artifact = artifact("github-exporter", github_exporter_app.OUTPUT_DIR, github_exporter_app.PINS_DIR)
    flux.flux_kustomization(
        flux_chart,
        "github-exporter",
        write_directory(root, github_exporter_artifact, github_exporter_app.chart, include_copied_components=True),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            monitoring_namespace_kustomization,
            # ServiceMonitor
            monitoring_crds_kustomization,
            external_secrets_operator_kustomization,
            # GrafanaDashboard
            grafana_operator_kustomization,
        ),
        description="GitHub API rate-limit metrics for the human and agent accounts.",
    )
    att_gateway_access_code_artifact = artifact(att_gateway_access_code.NAME, att_gateway_access_code.OUTPUT_DIR)
    att_gateway_access_code_kustomization = flux.flux_kustomization(
        flux_chart,
        att_gateway_access_code.NAME,
        write_directory(root, att_gateway_access_code_artifact, siblings=["access-code.sops.yaml"]),
        timeout="5m",
        depends_on=[flux.flux_kustomization_depends_on(monitoring_namespace_kustomization)],
        description="AT&T gateway device access code, for the exporter's login-only pages.",
    )
    att_gateway_exporter_artifact = artifact(
        "att-gateway-exporter", att_gateway_exporter_app.OUTPUT_DIR, att_gateway_exporter_app.PINS_DIR
    )
    flux.flux_kustomization(
        flux_chart,
        att_gateway_exporter_app.NAME,
        write_directory(
            root, att_gateway_exporter_artifact, att_gateway_exporter_app.chart, include_copied_components=True
        ),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            monitoring_namespace_kustomization,
            att_gateway_access_code_kustomization,
            # ServiceMonitor
            monitoring_crds_kustomization,
            # GrafanaDashboard
            grafana_operator_kustomization,
        ),
        description="AT&T gateway metrics: WAN, fiber optics, LAN ports, NAT sessions, speed tests.",
    )
    grocy_sf_artifact = artifact("grocy-sf", grocy_app.output_dir("sf"), grocy_mcp.output_dir("sf"), grocy_mcp.PINS_DIR)
    grocy_sf_kustomization = flux.flux_kustomization(
        flux_chart,
        "grocy-sf",
        grocy_sf_artifact,
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            volsync_kustomization,
            external_secrets_operator_kustomization,
            mcp_oauth_state_kustomization,
            # the ServiceMonitor/PodMonitor CRD
            monitoring_crds_kustomization,
            # Kyverno's failurePolicy: Fail webhooks admit the Deployments, Job, Namespace and HTTPRoute.
            kyverno_kustomization,
            cert_manager_environment_kustomization,
        ),
    )
    grocy_vallejo_artifact = artifact(
        "grocy-vallejo", grocy_app.output_dir("vallejo"), grocy_mcp.output_dir("vallejo"), grocy_mcp.PINS_DIR
    )
    grocy_vallejo_kustomization = flux.flux_kustomization(
        flux_chart,
        "grocy-vallejo",
        grocy_vallejo_artifact,
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            volsync_kustomization,
            external_secrets_operator_kustomization,
            mcp_oauth_state_kustomization,
            # the ServiceMonitor/PodMonitor CRD
            monitoring_crds_kustomization,
            # Kyverno's failurePolicy: Fail webhooks admit the Deployments, Job, Namespace and HTTPRoute.
            kyverno_kustomization,
            cert_manager_environment_kustomization,
        ),
    )
    haku_mailbox_artifact = artifact("haku-mailbox", haku_mailbox.OUTPUT_DIR)
    haku_flux_kustomizations.haku_mailbox(
        flux_chart,
        write_directory(
            root,
            haku_mailbox_artifact,
            haku_mailbox.chart,
            siblings=haku_mailbox.SOPS_FILES,
            components=["./image-pins"],
            config_map_generator=[haku_mailbox.CONFIG_MAP, haku_mailbox.INGRESS_CONFIG_MAP],
        ),
        cnpg_kustomization,
        cert_manager_kustomization,
        external_secrets_operator_kustomization,
        seaweedfs_operator_kustomization,
    )
    home_assistant_artifact = artifact("home-assistant", home_assistant_namespace.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        "home-assistant",
        home_assistant_artifact,
        timeout="10m",
        decryption=flux.SOPS_DECRYPTION,
        depends_on=flux.flux_kustomization_depends_on_many(
            volsync_kustomization,
            external_secrets_operator_kustomization,
            # Bucket, S3Identity and S3Credentials CRDs
            seaweedfs_operator_kustomization,
            # ServiceMonitor + PrometheusRule
            monitoring_crds_kustomization,
            # The recorder's Cluster
            cnpg_kustomization,
        ),
        description=(
            "Home Assistant with its recorder Postgres, encrypted Restic/VolSync backups and its dedicated private "
            "SeaweedFS S3 bucket."
        ),
    )
    matrix_user_provisioner_artifact = artifact(
        "matrix-user-provisioner", matrix_user_provisioner.OUTPUT_DIR, matrix_user_provisioner.PINS_DIR
    )
    matrix_user_provisioner.matrix_user_provisioner(
        flux_chart,
        write_directory(
            root, matrix_user_provisioner_artifact, matrix_user_provisioner.chart, include_copied_components=True
        ),
        external_secrets_operator_kustomization,
        matrix_kustomization,
    )
    nix_cache_artifact = artifact("nix-cache", nix_cache_attic.OUTPUT_DIR)
    nix_cache_directory = write_directory(
        root,
        nix_cache_artifact,
        nix_cache_attic.chart,
        siblings=["jwt-token.sops.yaml", "cache-keys.sops.yaml"],
        components=["./image-pins"],
        config_map_generator=[nix_cache_attic.NEXT_CONFIG_MAP, nix_cache_attic.ROTATORS_CONFIG_MAP],
    )
    nix_cache_kustomization = flux.flux_kustomization(
        flux_chart,
        "nix-cache",
        nix_cache_directory,
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            cnpg_kustomization,
            external_secrets_operator_kustomization,
            seaweedfs_operator_kustomization,
            piraeus_cluster_kustomization,
            cert_manager_environment_kustomization,
        ),
    )
    sdr_artifact = artifact("sdr", f"{PARKED_ROOT}/sdr")
    parked_flux_kustomizations.sdr(flux_chart, sdr_artifact, external_secrets_operator_kustomization)
    ssh_mcp_artifact = artifact("ssh-mcp", ssh_mcp_generation.OUTPUT_DIR)
    ssh_mcp_generation.ssh_mcp(
        flux_chart,
        write_directory(
            root,
            ssh_mcp_artifact,
            functools.partial(ssh_mcp_backend.chart, config=ssh_config, mesh=mesh),
            siblings=ssh_mcp_generation.KEY_FILES,
            namespace=ssh_mcp_config.NAMESPACE,
            components=["./image-pins"],
        ),
        external_secrets_operator_kustomization,
    )
    google_mcp_artifact = artifact("google-mcp", google_mcp.OUTPUT_DIR, google_mcp.PINS_DIR)
    flux.flux_kustomization(
        flux_chart,
        google_mcp.NAME,
        write_directory(root, google_mcp_artifact, google_mcp.chart, include_copied_components=True),
        description="Gmail/Calendar MCP backend for Agentplane staging.",
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(external_secrets_operator_kustomization),
    )
    study_casino_artifact = artifact("study-casino", study_casino_app.OUTPUT_DIR, study_casino_app.PINS_DIR)
    study_casino_kustomization = study_casino_app.study_casino(
        flux_chart,
        write_directory(
            root,
            study_casino_artifact,
            study_casino_app.chart,
            include_copied_components=True,
            config_map_generator=study_casino_app.config_maps(root),
        ),
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        seaweedfs_operator_kustomization,
        cert_manager_environment_kustomization,
    )
    study_casino_vpa_artifact = artifact(study_casino_app.VPA_NAME, study_casino_app.VPA_OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        study_casino_app.VPA_NAME,
        write_directory(root, study_casino_vpa_artifact, study_casino_app.vpa_chart),
        depends_on=flux.flux_kustomization_depends_on_many(vpa_kustomization, study_casino_kustomization),
    )
    litellm_artifact = artifact("litellm", litellm_namespace.OUTPUT_DIR)
    litellm_kustomization = litellm_proxy.litellm(
        flux_chart,
        litellm_artifact,
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        monitoring_crds_kustomization,
        seaweedfs_operator_kustomization,
        health_checks=[
            *flux.health_checks(litellm_database_chart, ["Cluster"]),
            *flux.health_checks(litellm_proxy_chart, ["Deployment", "HTTPRoute"]),
        ],
    )
    aiquota_artifact = artifact("aiquota", aiquota.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        aiquota.NAME,
        write_directory(
            root,
            aiquota_artifact,
            aiquota.chart,
            siblings=[f"{aiquota.BEARER_SECRET_NAME}.sops.yaml"],
            components=["./image-pins"],
            config_map_generator=[aiquota.CONFIG_CONFIG_MAP],
        ),
        description="aiquota API with Claude and Codex quota through the CLIProxyAPI integration.",
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            # Materializes the narrow mirrored copies of the API bearer for its
            # consumers; the source Secret stays SOPS-managed here.
            external_secrets_operator_kustomization,
            # Kyverno's failurePolicy: Fail webhooks admit the Deployment and HTTPRoute.
            kyverno_kustomization,
        ),
    )
    grocy_sf_user_perms_artifact = artifact(
        "grocy-sf-user-perms", grocy_user_perms.output_dir("sf"), grocy_user_perms.BASE_DIR, grocy_user_perms.PINS_DIR
    )
    flux.flux_kustomization(
        flux_chart,
        "grocy-sf-user-perms",
        grocy_sf_user_perms_artifact,
        timeout="5m",
        # bootstrap-never-converges: the Job's retries (no TTL) run from apply and Flux never recreates it.
        depends_on=flux.flux_kustomization_depends_on_many(grocy_sf_kustomization),
    )
    grocy_vallejo_user_perms_artifact = artifact(
        "grocy-vallejo-user-perms",
        grocy_user_perms.output_dir("vallejo"),
        grocy_user_perms.BASE_DIR,
        grocy_user_perms.PINS_DIR,
    )
    flux.flux_kustomization(
        flux_chart,
        "grocy-vallejo-user-perms",
        grocy_vallejo_user_perms_artifact,
        timeout="5m",
        # bootstrap-never-converges: the Job's retries (no TTL) run from apply and Flux never recreates it.
        depends_on=flux.flux_kustomization_depends_on_many(grocy_vallejo_kustomization),
    )
    ha_mcp_artifact = artifact("ha-mcp", ha_mcp.OUTPUT_DIR, ha_mcp.PINS_DIR)
    ha_mcp_kustomization = flux.flux_kustomization(
        flux_chart,
        ha_mcp.NAME,
        write_directory(root, ha_mcp_artifact, ha_mcp.chart, include_copied_components=True),
        timeout="5m",
        depends_on=flux.flux_kustomization_depends_on_many(
            external_secrets_operator_kustomization,
            # the ServiceMonitor CRD
            monitoring_crds_kustomization,
            cert_manager_environment_kustomization,
        ),
    )
    forgejo_token_rotation_artifact = artifact(
        "forgejo-token-rotation", forgejo_token_rotation.OUTPUT_DIR, forgejo_token_rotation.PINS_DIR
    )
    flux.flux_kustomization(
        flux_chart,
        forgejo_token_rotation.NAME,
        write_directory(
            root,
            forgejo_token_rotation_artifact,
            forgejo_token_rotation.chart,
            include_copied_components=True,
            config_map_generator=[forgejo_token_rotation.CONFIG_MAP],
        ),
        retry_interval=None,
        wait=None,
        timeout="2m",
        depends_on=flux.flux_kustomization_depends_on_many(
            external_secrets_operator_kustomization, cert_manager_environment_kustomization
        ),
    )
    haku_ui_image_webhook_artifact = artifact("haku-ui-image-webhook", haku_ui_image_webhook.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        haku_ui_image_webhook.NAME,
        write_directory(root, haku_ui_image_webhook_artifact, haku_ui_image_webhook.chart),
        retry_interval=None,
        wait=None,
        depends_on=flux.flux_kustomization_depends_on_many(external_secrets_operator_kustomization),
    )
    haku_workloads_artifact = artifact("haku-workloads", haku_workloads.OUTPUT_DIR)
    haku_workloads.haku_workloads(flux_chart, write_directory(root, haku_workloads_artifact, haku_workloads.chart))
    litellm_keys_tf_artifact = artifact("litellm-keys-tf", litellm_keys.OUTPUT_DIR)
    litellm_keys_tf_kustomization = flux.flux_kustomization(
        flux_chart,
        "litellm-keys-tf",
        write_directory(root, litellm_keys_tf_artifact, siblings=["buildbuddy-org-admin-api-key.sops.yaml"]),
        timeout="20m",
        depends_on=flux.flux_kustomization_depends_on_many(litellm_kustomization),
        description="Provide the BuildBuddy org-admin API key used by LiteLLM's live-test sync.",
    )
    litellm_crossplane_keys_artifact = artifact("litellm-crossplane-keys", litellm_crossplane_keys.OUTPUT_DIR)
    litellm_crossplane_keys_kustomization = litellm_crossplane_keys.resources(
        flux_chart,
        write_directory(
            root,
            litellm_crossplane_keys_artifact,
            litellm_crossplane_keys.chart,
            siblings=[
                "litellm-claude-subscription-clients-key.sops.yaml",
                "litellm-codex-clients-key.sops.yaml",
                "litellm-gemini-clients-key.sops.yaml",
                "litellm-antigravity-clients-key.sops.yaml",
            ],
        ),
        crossplane_provider_kustomization,
        litellm_kustomization,
    )
    buildbuddy_provider_artifact = artifact(
        buildbuddy_provider.NAME, buildbuddy_provider.OUTPUT_DIR, buildbuddy_provider.PINS_DIR
    )
    buildbuddy_provider_kustomization = buildbuddy_provider.resources(
        flux_chart,
        write_directory(root, buildbuddy_provider_artifact, buildbuddy_provider.chart, include_copied_components=True),
        crossplane_provider_kustomization,
        litellm_kustomization,
        cert_manager_environment_kustomization,
    )
    crossplane_provider_agentplane_artifact = artifact(
        crossplane_provider_agentplane.NAME,
        crossplane_provider_agentplane.OUTPUT_DIR,
        crossplane_provider_agentplane.PINS_DIR,
    )
    crossplane_provider_agentplane_kustomization = crossplane_provider_agentplane.resources(
        flux_chart,
        write_directory(
            root,
            crossplane_provider_agentplane_artifact,
            crossplane_provider_agentplane.chart,
            include_copied_components=True,
        ),
        crossplane_provider_kustomization,
        cert_manager_environment_kustomization,
    )
    litellm_buildbuddy_crossplane_artifact = artifact(
        litellm_buildbuddy_crossplane.NAME, litellm_buildbuddy_crossplane.OUTPUT_DIR
    )
    litellm_buildbuddy_crossplane.resources(
        flux_chart,
        write_directory(root, litellm_buildbuddy_crossplane_artifact, litellm_buildbuddy_crossplane.chart),
        buildbuddy_provider_kustomization,
        litellm_crossplane_keys_kustomization,
        litellm_keys_tf_kustomization,
    )
    haku_workspaces_app_artifact = artifact("haku-workspaces-app", haku_workspaces.OUTPUT_DIR)
    haku_workspaces.haku_workspaces(
        flux_chart,
        write_directory(root, haku_workspaces_app_artifact, haku_workspaces.chart),
        haku_rbac_kustomization,
        external_secrets_operator_kustomization,
    )
    haku_console_artifact = artifact("haku-console", haku_charts.PATH)
    haku_console_kustomization = haku_charts.haku_console(
        flux_chart,
        write_directory(
            root,
            haku_console_artifact,
            haku_charts.console_chart,
            siblings=haku_charts.EXTRA_RESOURCES,
            components=["./image-pins"],
        ),
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        monitoring_crds_kustomization,
        seaweedfs_operator_kustomization,
        cert_manager_environment_kustomization,
    )
    agentplane_staging_artifact = artifact("agentplane-staging", staging.LAYOUT.output_dir)
    agentplane_staging_kustomization = staging.agentplane_staging(
        flux_chart,
        agentplane_staging_artifact,
        agentplane_staging_health_checks,
        agentplane_crds_kustomization,
        cert_manager_trust_kustomization,
        cert_manager_environment_kustomization,
        cnpg_kustomization,
        external_secrets_operator_kustomization,
        kyverno_kustomization,
        monitoring_crds_kustomization,
        litellm_crossplane_keys_kustomization,
        crossplane_provider_agentplane_kustomization,
    )
    archive_artifact = artifact(gaffer_archive.NAME, gaffer_archive.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        gaffer_archive.NAME,
        write_directory(root, archive_artifact, gaffer_archive.chart),
        depends_on=flux.flux_kustomization_depends_on_many(
            agentplane_staging_kustomization, external_secrets_operator_kustomization
        ),
        namespace=gaffer_archive.GITHUB_APP_NAMESPACE,
        post_build=gaffer_archive.github_app_ids(),
    )
    agentplane_staging_vpa_artifact = artifact(staging_vpa.NAME, staging_vpa.OUTPUT_DIR)
    flux.flux_kustomization(
        flux_chart,
        staging_vpa.NAME,
        write_directory(root, agentplane_staging_vpa_artifact, staging_vpa.chart),
        depends_on=flux.flux_kustomization_depends_on_many(vpa_kustomization, agentplane_staging_kustomization),
    )
    agentplane_staging_delivery_artifact = artifact(
        "agentplane-staging-delivery", staging.LAYOUT.delivery_output_dir, staging.LAYOUT.image_pins
    )
    flux.flux_kustomization(
        flux_chart,
        agentplane_staging_delivery_artifact.name,
        write_directory(
            root, agentplane_staging_delivery_artifact, staging.delivery_chart, include_copied_components=True
        ),
        timeout="10m",
        depends_on=flux.flux_kustomization_depends_on_many(agentplane_staging_kustomization),
    )
    public_coder_agent_access_artifact = artifact("public-coder-agent-access", public_coder_app.ACCESS_DIR)
    public_coder_agent_access_kustomization = public_coder_app.public_coder_agent_access(
        flux_chart,
        write_directory(
            root, public_coder_agent_access_artifact, public_coder_app.namespace_chart, public_coder_app.rbac_chart
        ),
    )
    public_coder_agent_app_artifact = artifact("public-coder-agent-app", public_coder_app.APP_DIR)
    public_coder_app.public_coder_agent_app(
        flux_chart,
        public_coder_agent_app_artifact,
        external_secrets_operator_kustomization,
        agentplane_staging_kustomization,
    )
    namespace_dependencies = {
        "activitywatch": activitywatch_kustomization,
        "agent-sandbox-system": agent_sandbox_controller_kustomization,
        "airlock": airlock_kustomization,
        "authentik": authentik_kustomization,
        "cert-manager": cert_manager_kustomization,
        "cli-proxy-api": cli_proxy_api_kustomization,
        "clickhouse": clickhouse_kustomization,
        "cnpg-system": cnpg_kustomization,
        "external-dns": external_dns_kustomization,
        "haku-console": haku_console_kustomization,
        "forgejo": forgejo_kustomization,
        "gatus": gatus_kustomization,
        "grocy-sf": grocy_sf_kustomization,
        "grocy-vallejo": grocy_vallejo_kustomization,
        "ha-mcp": ha_mcp_kustomization,
        "haku-ci": haku_ci_kustomization,
        "haku-sandbox": haku_rbac_kustomization,
        "kyverno": kyverno_kustomization,
        "litellm": litellm_kustomization,
        "loki": loki_kustomization,
        "monitoring": monitoring_namespace_kustomization,
        "nix-cache": nix_cache_kustomization,
        "node-feature-discovery": node_feature_discovery_kustomization,
        "nvidia-device-plugin": nvidia_device_plugin_kustomization,
        "oci-cache": oci_cache_kustomization,
        "ollama": ollama_kustomization,
        "piraeus-operator": piraeus_operator_kustomization,
        "piraeus-cluster": piraeus_cluster_kustomization,
        "plaid-mcp": plaid_mcp_kustomization,
        "proxmox-proxy": proxmox_proxy_kustomization,
        "public-coder-agent": public_coder_agent_access_kustomization,
        "study-casino": study_casino_kustomization,
        "tana-mcp": tana_mcp_kustomization,
    }
    binding_delegation.write_delegations(
        root, flux_chart, staging.ENV, namespace_dependencies, staging.ASSIGNABLE_GRANTS
    )
    agent_namespace_rbac.write_namespace_bindings(root, flux_chart, claude_rbac_kustomization)
    write_artifact_generators(
        root,
        ducktape=[
            agentplane_staging_artifact,
            archive_artifact,
            agentplane_staging_delivery_artifact,
            agentplane_staging_db_backups_artifact,
            monitoring_stack_artifact,
            buildbuddy_executor_artifact,
            buildbuddy_kvm_worker_artifact,
            buildbuddy_kvm_autoscaler_artifact,
            ntfy_artifact,
            claude_rbac_artifact,
            authentik_artifact,
            authentik_tf_artifact,
            cert_manager_artifact,
            cert_manager_environment_artifact,
            cnpg_artifact,
            crossplane_artifact,
            crossplane_litellm_provider_artifact,
            crossplane_opentofu_provider_artifact,
            route53_domain_delegation_artifact,
            crossplane_forgejo_agentydragon_artifact,
            external_secrets_config_artifact,
            external_secrets_operator_artifact,
            forgejo_artifact,
            gitlab_dependencies_artifact,
            gitlab_app_artifact,
            gitlab_bootstrap_artifact,
            gitlab_gitops_artifact,
            gitlab_integrations_artifact,
            gitlab_spike_dependencies_artifact,
            gitlab_spike_app_artifact,
            gitlab_spike_bootstrap_artifact,
            gitlab_spike_gitops_artifact,
            forgejo_images_artifact,
            gateway_artifact,
            kyverno_artifact,
            litellm_keys_tf_artifact,
            litellm_crossplane_keys_artifact,
            buildbuddy_provider_artifact,
            crossplane_provider_agentplane_artifact,
            litellm_buildbuddy_crossplane_artifact,
            reflector_artifact,
            seaweedfs_cluster_artifact,
            seaweedfs_operator_artifact,
            tofu_controller_artifact,
            tofu_controller_vpa_artifact,
            tofu_state_db_artifact,
            mcp_oauth_state_artifact,
            valkey_artifact,
            kyverno_policies_artifact,
            agentplane_crds_artifact,
            monitoring_namespace_artifact,
            haku_namespace_artifact,
            volsync_artifact,
            cert_manager_trust_artifact,
            agent_sandbox_controller_artifact,
            grafana_helmrepository_artifact,
            kubevirt_artifact,
            clickhouse_artifact,
            github_secrets_sync_secrets_artifact,
            grafana_instance_artifact,
            haku_rbac_artifact,
            seaweedfs_csi_artifact,
            seaweedfs_public_s3_artifact,
            seaweedfs_external_credentials_artifact,
            tana_mcp_artifact,
            authentik_jwt_rotation_artifact,
            cdi_artifact,
            flux_image_automation_ghcr_artifact,
            grafana_operator_artifact,
            grocy_sf_artifact,
            grocy_vallejo_artifact,
            home_assistant_artifact,
            litellm_artifact,
            nix_cache_artifact,
            nvidia_device_plugin_artifact,
            nvidia_runtimeclass_artifact,
            claude_sandbox_secrets_artifact,
            forgejo_token_rotation_artifact,
            ha_mcp_artifact,
            kubectl_passthrough_mcp_artifact,
            loki_read_proxy_artifact,
            plaid_mcp_artifact,
            roaming_node_controller_artifact,
            public_coder_agent_access_artifact,
            session_archive_artifact,
            session_backup_artifact,
            activitywatch_artifact,
            airlock_artifact,
            alloy_otlp_bearer_artifact,
            agent_shared_rbac_artifact,
            aiquota_artifact,
            clickhouse_grafana_artifact,
            attendant_artifact,
            atuin_artifact,
            atuin_user_provisioner_artifact,
            authentik_db_backups_artifact,
            claude_session_sync_artifact,
            platform_sessions_artifact,
            platform_sessions_remote_artifact,
            cli_proxy_api_artifact,
            clickhouse_operator_artifact,
            clickhouse_schema_artifact,
            cpap_sync_artifact,
            dcgm_exporter_artifact,
            descheduler_artifact,
            dns_automation_artifact,
            external_dns_artifact,
            external_dns_records_artifact,
            flux_annotations_artifact,
            flux_image_automation_forgejo_artifact,
            flux_webhook_artifact,
            cdviz_database_artifact,
            cdviz_app_artifact,
            forgejo_gitops_artifact,
            budget_namespace_artifact,
            gaffer_private_source_artifact,
            gatus_artifact,
            github_tf_artifact,
            github_exporter_artifact,
            att_gateway_exporter_artifact,
            att_gateway_access_code_artifact,
            goldilocks_artifact,
            google_mcp_artifact,
            grocy_sf_user_perms_artifact,
            grocy_vallejo_user_perms_artifact,
            haku_console_artifact,
            haku_mailbox_artifact,
            haku_forgejo_tea_artifact,
            haku_ui_image_webhook_artifact,
            haku_workloads_artifact,
            haku_workspaces_app_artifact,
            host_firewall_artifact,
            haku_ci_artifact,
            headlamp_app_artifact,
            infra_drift_artifact,
            keda_artifact,
            kube_api_proxy_artifact,
            kube_system_artifact,
            kubevirt_cdi_operator_artifact,
            kubevirt_operator_artifact,
            kubevirt_vpa_artifact,
            langfuse_artifact,
            matrix_app_artifact,
            matrix_user_provisioner_artifact,
            metrics_server_artifact,
            monitoring_alloy_artifact,
            monitoring_gateway_probe_artifact,
            monitoring_home_application_probes_artifact,
            monitoring_home_switch_artifact,
            monitoring_loki_artifact,
            monitoring_mimir_artifact,
            monitoring_mktxp_artifact,
            monitoring_smokeping_artifact,
            monitoring_tempo_artifact,
            node_feature_discovery_artifact,
            oci_cache_artifact,
            checkpoint_artifact,
            ollama_app_artifact,
            piraeus_operator_artifact,
            piraeus_cluster_artifact,
            platform_monitoring_artifact,
            proxmox_proxy_artifact,
            reloader_artifact,
            seaweedfs_drivefs_artifacts_bucket_artifact,
            seaweedfs_loom_gym_bucket_artifact,
            seaweedfs_pr_visuals_bucket_artifact,
            ssh_mcp_artifact,
            study_casino_artifact,
            study_casino_vpa_artifact,
            talos_cloud_controller_manager_artifact,
            user_agentydragon_artifact,
            talos_logs_artifact,
            vpa_artifact,
            flux_system_vpa_artifact,
            agentplane_staging_vpa_artifact,
            website_artifact,
            home_switch_module,
        ],
        flux_system=[external_creds_artifact],
    )
    add_fleet_rules(flux_app)
    flux_app.synth()


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--output-root", type=Path, default=get_build_workspace_directory())
    generate_manifests(parser.parse_args().output_root)


if __name__ == "__main__":
    main()
