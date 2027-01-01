"""What the namespace grants an Environment: SVID-protected service routes and Kubernetes access."""

from __future__ import annotations

import json
import os
import subprocess
from typing import Any

import pytest_bazel
import yaml
from more_itertools import one
from python.runfiles import Runfiles

from agentplane.egress.settings import CONFIG_FILE_ENV, DATABASE_URL_ENV
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    SESSION_DISPATCHER_URI,
)
from cluster.cdk8s.agentplane import (
    environment_service,
    exposed_services,
    github_observer,
    history_service,
    kubernetes_account_ref,
    launcher_relay,
    llm_ingress,
    mounted_settings,
    platform_routes,
    session_dispatcher,
    staging,
    workload_tls,
)
from cluster.cdk8s.agentplane.egress import (
    BASELINE_POLICY,
    GITHUB_AGENTYDRAGON_AGENT_POLICY,
    INFERENCE_ALL_MODELS_POLICY,
    INFERENCE_EXPERIMENTS_POLICY,
    KUBERNETES_HOST,
    PROXY_PORT,
    PUBLIC_INTERNET_POLICY,
    admin,
)
from cluster.cdk8s.testing.manifests import find_resource


def test_staging_auto_approvals(staging_manifests: list[dict[str, Any]], runfiles: Runfiles) -> None:
    # Only approval grants already have the service wire shape. Egress grants still
    # contain Crossplane credential names until reconciliation.
    specs = {
        m["metadata"]["name"]: {"grants": [g for g in m["spec"]["forProvider"]["grants"] if "autoApprove" in g]}
        for m in staging_manifests
        if m["kind"] == "PolicySet"
    }
    subprocess.run([runfiles.root() / os.environ["CHECK_APPROVALS"]], input=json.dumps(specs), text=True, check=True)


def test_egress_proxy_settings_and_credentials(staging_manifests: list[dict[str, Any]]) -> None:
    pod = find_resource(staging_manifests, "Deployment", "egress")["spec"]["template"]["spec"]
    proxy = one(container for container in pod["containers"] if container["name"] == "proxy")
    proxy_env = {entry["name"]: entry for entry in proxy["env"]}
    assert {name for name in proxy_env if name.startswith("AGENTPLANE_EGRESS_")} == {CONFIG_FILE_ENV, DATABASE_URL_ENV}
    database = proxy_env[DATABASE_URL_ENV]["valueFrom"]["secretKeyRef"]
    assert database == {"name": "postgres-egress", "key": "uri"}
    assert not any(
        m["kind"] == "ConfigMap" and m["metadata"]["name"] == "egress-go-settings" for m in staging_manifests
    )
    config = mounted_settings.egress(staging_manifests)
    assert config["decision_watch_queues"] == {"listener": 2048, "subscriber": 16, "window_subscriber": 16}
    assert config["database_operation_timeout"] == "2s"
    assert config["pgcancel_worker_limit"] == 32
    assert config["upstream_pools"] == {
        "max_cached_upstreams": 256,
        "max_idle_per_upstream": 4,
        "idle_timeout": "90s",
        "tls_handshake_timeout": "10s",
    }
    assert config["postgres"] == {
        "cancel_capacity": 2000,
        "cancel_workers": 8,
        "cancel_timeout": "10s",
        "setup_timeout": "30s",
        "drain_grace": "3s",
    }
    assert config["rules_namespace"] == staging.ENV.namespace
    assert sorted(config["allowed_service_account_namespaces"]) == sorted(
        [staging.ENV.namespace, *staging.ENV.egress.external_workload_namespaces]
    )
    assert config["admin_grpc_service_callers"] == [APP_URI, ACTIONS_URI]
    assert pod["automountServiceAccountToken"] is True
    assert config["local_api_server"] == {
        "host": KUBERNETES_HOST,
        "port": 443,
        "token_file": "/var/run/secrets/kubernetes.io/serviceaccount/token",
    }


def test_postgres_server_cas_are_in_the_proxy_upstream_bundle(staging_manifests: list[dict[str, Any]]) -> None:
    pod = find_resource(staging_manifests, "Deployment", "egress")["spec"]["template"]["spec"]
    ca = one(v for v in pod["volumes"] if v["name"] == "upstream-ca")["configMap"]["name"]
    bundle = find_resource(staging_manifests, "Bundle", ca)
    assert [src["secret"] for src in bundle["spec"]["sources"] if "secret" in src] == [
        {"name": "agentplane-plaid-postgres-ca", "key": "ca.crt"}
    ]
    # Keep database trust out of the interception bundle distributed to Environments.
    runner = find_resource(staging_manifests, "Bundle", staging.ENV.egress.ca_secret_name)
    assert not any(
        src.get("secret", {}).get("name") == "agentplane-plaid-postgres-ca" for src in runner["spec"]["sources"]
    )


def test_staging_requires_the_tls_hop(staging_manifests: list[dict[str, Any]]) -> None:
    deployment = find_resource(staging_manifests, "Deployment", "egress")
    proxy = one(
        container for container in deployment["spec"]["template"]["spec"]["containers"] if container["name"] == "proxy"
    )
    ports = {port["containerPort"] for port in proxy["ports"]}
    assert admin(staging.ENV.namespace).pod_port in ports
    settings = mounted_settings.egress(staging_manifests)
    assert settings["forward"]["listen_address"] == f"0.0.0.0:{PROXY_PORT}"
    assert settings["forward"]["spiffe"]["ca_file"]
    api = admin(staging.ENV.namespace)
    assert api.authority in settings["tls_passthrough_targets"]


def test_tls_hop_and_rules_add_only_bound_environment_readers_and_tls_ports(
    staging_manifests: list[dict[str, Any]],
) -> None:
    deployment = find_resource(staging_manifests, "Deployment", "egress")
    proxy = one(
        container for container in deployment["spec"]["template"]["spec"]["containers"] if container["name"] == "proxy"
    )
    service = find_resource(staging_manifests, "Service", "egress")
    assert one(port for port in service["spec"]["ports"] if port["port"] == PROXY_PORT)
    assert one(port for port in proxy["ports"] if port["containerPort"] == PROXY_PORT)

    role = find_resource(staging_manifests, "Role", "egress")
    # The proxy resolves workload SVIDs through PolicyService; it retains only the Kubernetes reads
    # needed for ServiceAccount-backed credentials.
    assert {"apiGroups": [""], "resources": ["serviceaccounts"], "verbs": ["get"]} in role["rules"]
    all_resources = [resource for rule in role["rules"] for resource in rule["resources"]]
    assert "pods" not in all_resources

    certificate = find_resource(staging_manifests, "Certificate", "agentplane-egress-proxy")
    assert certificate["spec"]["uris"] == ["spiffe://agentplane/egress-proxy"]
    assert "server auth" in certificate["spec"]["usages"]

    policy = find_resource(staging_manifests, "CiliumNetworkPolicy", "egress")["spec"]
    ingress_ports = {
        int(port["port"])
        for rule in policy["ingress"]
        for port_rule in rule.get("toPorts", [])
        for port in port_rule["ports"]
    }
    assert PROXY_PORT in ingress_ports


def test_standing_approvals_never_select_service_authority(staging_manifests: list[dict[str, Any]]) -> None:
    settings = mounted_settings.actions(staging_manifests)
    profiles = settings["execution_profiles"]
    caller_profile = one(
        key
        for key, profile in profiles.items()
        if profile["execution_mode"] == "EXECUTION_PROFILE_MODE_CALLER_IDENTITY"
    )
    service_profile = one(
        key for key, profile in profiles.items() if profile["execution_mode"] == "EXECUTION_PROFILE_MODE_ACTION_SERVICE"
    )
    groups = {
        "environments",
        "executor",
        "sessions",
        "history",
        "history_wait",
        "threads",
        "policy",
        "egress_rules",
        "egress_admin",
    }
    for group in groups:
        assert settings["action_groups"][group]["service_profile_id"] == service_profile
    assert settings["action_groups"]["history_wait"]["caller_profile_id"] == caller_profile

    # A standing grant selecting service authority for these groups would bypass operator review.
    for obj in staging_manifests:
        if obj["kind"] == "PolicySet":
            for entry in obj["spec"]["forProvider"]["grants"]:
                if "autoApprove" not in entry:
                    continue
                policy = entry["autoApprove"]
                approved = policy["actions"]
                assert "*" not in approved
                if "environments" in approved:
                    assert policy["executionProfileId"] == caller_profile
                if policy.get("executionProfileId") == service_profile:
                    assert groups.isdisjoint(approved)


def test_public_internet_is_available_but_never_implicitly_granted(staging_manifests: list[dict[str, Any]]) -> None:
    public = find_resource(staging_manifests, "PolicySet", PUBLIC_INTERNET_POLICY)
    assert public["spec"]["forProvider"]["grants"] == [{"http": {"hosts": ["*"]}}]
    assert not any(
        binding["kind"] == "PolicyBinding"
        and PUBLIC_INTERNET_POLICY in [ref["name"] for ref in binding["spec"]["forProvider"]["policySetRefs"]]
        for binding in staging_manifests
    )


def test_baseline_has_no_projected_workload_token_route(staging_manifests: list[dict[str, Any]]) -> None:
    """Command boxes use reviewed Identity delegation; API credentials use explicit account impersonation."""
    baseline = find_resource(staging_manifests, "PolicySet", BASELINE_POLICY)
    assert not any(
        KUBERNETES_HOST in rule.get("http", {}).get("hosts", []) for rule in baseline["spec"]["forProvider"]["grants"]
    )
    assert not any(
        doc["kind"] == "EgressCredential" and doc["metadata"]["name"] == "kubernetes-workload"
        for doc in staging_manifests
    )


def test_no_workload_route_to_github_observer(staging_manifests: list[dict[str, Any]]) -> None:
    policy = find_resource(staging_manifests, "PolicySet", BASELINE_POLICY)
    assert all(
        github_observer.service(staging.ENV.namespace).fqdn not in rule.get("http", {}).get("hosts", [])
        for rule in policy["spec"]["forProvider"]["grants"]
    )
    proxy_settings = mounted_settings.egress(staging_manifests)
    endpoint = github_observer.service(staging.ENV.namespace)
    assert endpoint.authority not in proxy_settings["tls_passthrough_targets"]
    observer_settings = mounted_settings.github_observer(staging_manifests)
    assert observer_settings["rpc"]["listen_address"] == f"0.0.0.0:{endpoint.pod_port}"


def test_llm_runner_traffic_uses_its_svid_listener(staging_manifests: list[dict[str, Any]]) -> None:
    llm_service = find_resource(staging_manifests, "Service", "llm-ingress")
    llm_port = one(port["port"] for port in llm_service["spec"]["ports"])

    settings = mounted_settings.egress(staging_manifests)
    workload = llm_ingress.service(staging.ENV.namespace)
    assert workload.authority in settings["tls_passthrough_targets"]

    llm_settings = mounted_settings.llm_ingress(staging_manifests)
    assert llm_settings["rpc"]["listen_address"] == f"0.0.0.0:{llm_port}"
    assert llm_settings["rpc"]["spiffe"]["ca_file"] == workload_tls.TRUST_BUNDLE_FILE
    assert llm_settings["central_sampler_services"] == [CENTRAL_SAMPLER_URI]

    pod = find_resource(staging_manifests, "Deployment", "llm-ingress")["spec"]["template"]["spec"]
    ingress = one(container for container in pod["containers"] if container["name"] == "ingress")
    readiness_command = ingress["readinessProbe"]["exec"]["command"]
    liveness = ingress["livenessProbe"]
    assert "--service" not in readiness_command
    assert liveness["tcpSocket"]["port"] == workload.pod_port
    assert liveness["initialDelaySeconds"] == 20
    assert liveness["periodSeconds"] == 30
    assert liveness["timeoutSeconds"] == 5

    certificate = find_resource(staging_manifests, "Certificate", "llm-ingress-workload")
    assert certificate["spec"]["uris"] == [LLM_INGRESS_URI]
    assert "server auth" in certificate["spec"]["usages"]

    assert pod["automountServiceAccountToken"] is False
    account = find_resource(staging_manifests, "ServiceAccount", "llm-ingress")
    assert account["automountServiceAccountToken"] is False

    baseline_policy = find_resource(staging_manifests, "PolicySet", BASELINE_POLICY)
    allowed_hosts = [
        host
        for rule in baseline_policy["spec"]["forProvider"]["grants"]
        for host in rule.get("http", {}).get("hosts", [])
    ]
    assert llm_ingress.service(staging.ENV.namespace).fqdn not in allowed_hosts

    network_policy = find_resource(staging_manifests, "CiliumNetworkPolicy", "llm-ingress")["spec"]
    assert all("kube-apiserver" not in rule.get("toEntities", []) for rule in network_policy["egress"])
    assert any(
        int(port["port"]) == workload.pod_port
        for rule in network_policy["ingress"]
        for port_rule in rule.get("toPorts", [])
        for port in port_rule["ports"]
    )


def test_managed_cli_service_origins_use_svid_routes(staging_manifests: list[dict[str, Any]]) -> None:
    """Keep managed CLI origins credential-free while the sidecar presents its Environment SVID."""
    namespace = staging.ENV.namespace
    sessions = session_dispatcher.sessions_service(namespace)
    sessions_authority = sessions.authority
    legacy_authority = f"session-dispatcher.{namespace}.svc.cluster.local:8080"
    history = history_service.service(namespace)
    history_origin = history.authority
    listener_url = platform_routes.listener_url()
    environments = environment_service.environments_service(namespace)
    baseline = find_resource(staging_manifests, "PolicySet", BASELINE_POLICY)
    assert all(
        sessions.fqdn not in rule.get("http", {}).get("hosts", []) for rule in baseline["spec"]["forProvider"]["grants"]
    )
    proxy_settings = mounted_settings.egress(staging_manifests)
    assert environments.authority not in proxy_settings["tls_passthrough_targets"]
    assert {sessions_authority, history.authority} <= set(proxy_settings["tls_passthrough_targets"])

    session_routes: list[dict[str, Any]] = []
    history_configured: list[dict[str, Any]] = []
    environments_configured: list[dict[str, Any]] = []
    for item in staging_manifests:
        if item["kind"] != "ConfigMap" or "settings.yaml" not in item.get("data", {}):
            continue
        settings = yaml.safe_load(item["data"]["settings.yaml"])
        routes = settings.get("workload_routes", {})
        assert legacy_authority not in routes
        assert history_origin not in routes, "Runtime's History ingress already sends opaque TLS"
        if sessions_authority in routes:
            session_routes.append(routes[sessions_authority])
        platform = settings.get("platform_routes", {}).get("routes", {})
        if "environments" in platform:
            environments_configured.append(platform["environments"])
            executor = platform["executor"]
            assert executor["service_prefixes"] == ["/agentplane.executor.Executor/"]
            assert executor["upstream"] == sessions_authority
            assert executor["transport"] == {"tls_connect": {"server_uri": SESSION_DISPATCHER_URI}}
        if "history" in platform:
            history_configured.append(platform["history"])

    assert session_routes
    for route in session_routes:
        assert route["upstream"] == sessions_authority
        assert route["server_uri"] == SESSION_DISPATCHER_URI

    assert history_configured
    for route in history_configured:
        assert route["service_prefixes"] == ["/agentplane.history_service.HistoryService/"]
        assert route["upstream"] == history.authority
        assert route["transport"] == {"tls_connect": {"server_uri": HISTORY_SERVICE_URI}}

    assert environments_configured
    for route in environments_configured:
        assert route["service_prefixes"] == ["/agentplane.environments.v1.EnvironmentService/"]
        assert route["upstream"] == sessions_authority
        assert route["transport"] == {"tls_connect": {"server_uri": SESSION_DISPATCHER_URI}}

    pod_setup = find_resource(staging_manifests, "ConfigMap", "environment-pod-setup")
    pod_spec = json.loads(pod_setup["data"]["pod.json"])["spec"]
    pod_runner = one(container for container in pod_spec["containers"] if container["name"] == "environment-runtime")
    pod_env = {entry["name"]: entry["value"] for entry in pod_runner["env"] if "value" in entry}
    assert not any(name.startswith("AGENTPLANE_") and name.endswith("_CREDENTIAL") for name in pod_env)
    assert all(
        source.get("serviceAccountToken", {}).get("audience")
        not in {"session-dispatcher", "agentplane-history-service"}
        for volume in pod_spec["volumes"]
        for source in volume.get("projected", {}).get("sources", [])
    )

    vm_runtime = json.loads(
        find_resource(staging_manifests, "ConfigMap", "environment-vm-config")["data"]["environment-runtime.json"]
    )
    for env, listener in (
        (pod_env, listener_url),
        (vm_runtime["harness_environment"]["values"], platform_routes.listener_url(host=launcher_relay.GUEST_GATEWAY)),
    ):
        services = json.loads(env[exposed_services.RPC_SERVICES_ENV])["services"]
        service_urls = {entry["name"]: entry["url"] for entry in services}
        assert service_urls["sessions"] == f"http://{sessions_authority}"
        assert service_urls["history"] == listener
        assert service_urls["environments"] == listener
        assert service_urls["executor"] == listener


def test_cli_lists_only_services_its_environment_reaches(staging_manifests: list[dict[str, Any]]) -> None:
    """Each CLI entry is a sidecar platform route or an address the central proxy passes through."""
    passthrough = set(mounted_settings.egress(staging_manifests)["tls_passthrough_targets"])
    routed = {
        prefix
        for item in staging_manifests
        if item["kind"] == "ConfigMap" and "settings.yaml" in item.get("data", {})
        for route in yaml.safe_load(item["data"]["settings.yaml"]).get("platform_routes", {}).get("routes", {}).values()
        for prefix in route["service_prefixes"]
    }
    pod_spec = json.loads(find_resource(staging_manifests, "ConfigMap", "environment-pod-setup")["data"]["pod.json"])[
        "spec"
    ]
    pod_runner = one(container for container in pod_spec["containers"] if container["name"] == "environment-runtime")
    pod_env = {entry["name"]: entry["value"] for entry in pod_runner["env"] if "value" in entry}
    vm_runtime = json.loads(
        find_resource(staging_manifests, "ConfigMap", "environment-vm-config")["data"]["environment-runtime.json"]
    )
    for listed, listener in (
        (pod_env, platform_routes.listener_url()),
        (vm_runtime["harness_environment"]["values"], platform_routes.listener_url(host=launcher_relay.GUEST_GATEWAY)),
    ):
        services = json.loads(listed[exposed_services.RPC_SERVICES_ENV])["services"]
        assert services
        for entry in services:
            if entry["url"] == listener:
                assert f"/{entry['service']}/" in routed, entry["name"]
            else:
                assert entry["url"].removeprefix("http://") in passthrough, entry["name"]


def test_github_policy_admits_the_write_verbs_a_pr_lifecycle_needs(staging_manifests: list[dict[str, Any]]) -> None:
    """The bot can finish a pull request, not only open one.

    GitHub answers a PR description with PATCH and `update-branch`/`merge` with PUT; a review comment
    or a merged head branch sits behind DELETE. POST alone leaves an Environment able to file a change and
    unable to correct it. Pinned in both directions so that trimming a verb stays a decision rather
    than a side effect of tidying, and so the rule stays unpathed rather than narrowing quietly.
    """
    github = find_resource(staging_manifests, "PolicySet", GITHUB_AGENTYDRAGON_AGENT_POLICY)
    rule = one(github["spec"]["forProvider"]["grants"])["http"]
    assert set(rule["methods"]) == {"GET", "POST", "PUT", "PATCH", "DELETE"}
    assert rule["credentialRef"] == {"name": "github-pat"}
    # Unpathed: the verb list bounds the method, while the PAT behind it stays whole (egress.py).
    assert "paths" not in rule


def test_staging_launch_presets_bind_identity_compatible_rules_and_keep_account_grants(
    staging_manifests: list[dict[str, Any]],
) -> None:
    """Preset Identities use account egress, while their existing account grants retain preset RBAC."""
    launches = mounted_settings.preset_launch_sets(staging_manifests)
    policies = {
        doc["metadata"]["name"]: doc["spec"]["forProvider"]["grants"]
        for doc in staging_manifests
        if doc["kind"] == "PolicySet"
    }
    for preset, launch_policies in launches.items():
        assert all(
            not any(k.startswith("kubernetes") for k in rule) for name in launch_policies for rule in policies[name]
        ), preset
        assert all(
            rule.get("credentialRef", {}).get("name") != "kubernetes-workload"
            for name in launch_policies
            for grant in policies[name]
            for rule in grant.values()
        ), preset

    for preset in ("public-coder", "finance-agent", "haku"):
        ref = kubernetes_account_ref.account(staging.ENV.namespace, preset)
        assert ref.credential_name in launches[preset]
        find_resource(staging_manifests, "ServiceAccount", ref.name)

    for name in ("coinbase", "ovh-billing"):
        assert policies[name]
        assert all("http" in rule for rule in policies[name])
        assert f"{name}-identity" not in policies


def test_ovh_billing_is_a_named_read_only_credential_with_scoped_egress(
    staging_manifests: list[dict[str, Any]],
) -> None:
    secret = find_resource(staging_manifests, "ExternalSecret", "ovh-billing-credentials")
    assert {item["secretKey"] for item in secret["spec"]["data"]} == {
        "application_key",
        "application_secret",
        "consumer_key",
    }
    role = find_resource(staging_manifests, "Role", "ovh-billing-reader")
    assert role["rules"] == [
        {"apiGroups": [""], "resources": ["secrets"], "resourceNames": ["ovh-billing-credentials"], "verbs": ["get"]}
    ]
    policy = find_resource(staging_manifests, "PolicySet", "ovh-billing")
    egress = one(rule["http"] for rule in policy["spec"]["forProvider"]["grants"] if "http" in rule)
    assert egress["hosts"] == ["api.us.ovhcloud.com"]
    assert egress["methods"] == ["GET"]
    assert set(egress["paths"]) == {
        "/1.0/auth/time",
        "/1.0/me/bill",
        "/1.0/me/bill/**",
        "/1.0/service",
        "/1.0/service/**",
    }
    assert "credentialRef" not in egress


def test_inference_is_granted_separately_from_platform_operations(staging_manifests: list[dict[str, Any]]) -> None:
    granted = find_resource(staging_manifests, "PolicySet", INFERENCE_EXPERIMENTS_POLICY)
    baseline = find_resource(staging_manifests, "PolicySet", BASELINE_POLICY)
    for binding in (doc for doc in staging_manifests if doc["kind"] == "PolicyBinding"):
        policies = [ref["name"] for ref in binding["spec"]["forProvider"]["policySetRefs"]]
        if BASELINE_POLICY in policies:
            assert INFERENCE_EXPERIMENTS_POLICY in policies
    inference_hosts = {host for rule in granted["spec"]["forProvider"]["grants"] for host in rule["http"]["hosts"]}
    assert inference_hosts.isdisjoint(
        host for rule in baseline["spec"]["forProvider"]["grants"] for host in rule.get("http", {}).get("hosts", [])
    )
    name = "litellm-cheap-experiments"
    denied_paths = {"/key/generate", "/key/info", "/user/new", "/config/update"}
    rules = [grant["http"] for grant in granted["spec"]["forProvider"]["grants"]]
    assert rules
    assert all(rule["credentialRef"] == {"name": name} for rule in rules)
    assert all(rule["clusterInternal"] and rule["paths"] for rule in rules)
    assert all("*" not in path for rule in rules for path in rule["paths"])
    assert denied_paths.isdisjoint(path for rule in rules for path in rule["paths"])
    assert any("POST" in rule["methods"] and "/v1/chat/completions" in rule["paths"] for rule in rules)
    assert all(set(rule["methods"]) <= {"GET", "POST"} for rule in rules)
    credential = find_resource(staging_manifests, "EgressCredential", name)
    source = credential["spec"]["forProvider"]["source"]["secretRef"]
    secret = find_resource(staging_manifests, "ExternalSecret", source["name"])
    assert secret["metadata"]["namespace"] == f"{staging.ENV.namespace}-egress-credentials"
    assert source["key"] in {item["secretKey"] for item in secret["spec"]["data"]}


def test_all_models_grants_only_the_existing_litellm_endpoints(staging_manifests: list[dict[str, Any]]) -> None:
    experiments = find_resource(staging_manifests, "PolicySet", INFERENCE_EXPERIMENTS_POLICY)
    all_models = find_resource(staging_manifests, "PolicySet", INFERENCE_ALL_MODELS_POLICY)
    expected = [
        {"http": {**rule["http"], "credentialRef": {"name": "litellm-all-models"}}}
        for rule in experiments["spec"]["forProvider"]["grants"]
        if rule["http"].get("credentialRef") == {"name": "litellm-cheap-experiments"}
    ]
    assert expected
    assert all_models["spec"]["forProvider"]["grants"] == expected
    credential = find_resource(staging_manifests, "EgressCredential", "litellm-all-models")
    source = credential["spec"]["forProvider"]["source"]["secretRef"]
    secret = find_resource(staging_manifests, "ExternalSecret", source["name"])
    assert secret["metadata"]["namespace"] == f"{staging.ENV.namespace}-egress-credentials"
    assert source["key"] in {item["secretKey"] for item in secret["spec"]["data"]}
    for policy in staging_manifests:
        if policy["kind"] == "PolicySet" and policy != all_models:
            assert all(
                rule.get("credentialRef") != {"name": "litellm-all-models"}
                for grant in policy["spec"]["forProvider"]["grants"]
                for rule in grant.values()
            )


if __name__ == "__main__":
    pytest_bazel.main()
