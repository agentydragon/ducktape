"""haku-gitlab-ci: the GitLab Runner for the `haku/haku-state` project. A Kubernetes-executor manager
starts one unprivileged Pod per job in this namespace; their external egress goes through this
namespace's egress relay (egress_gateway.py). See README.md.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import ServiceAccount

from cluster.cdk8s import cilium, namespaces, node_scheduling
from cluster.cdk8s.flux import (
    Kustomization,
    RenderedDirectory,
    flux_kustomization,
    flux_kustomization_depends_on_many,
    health_checks,
)
from cluster.cdk8s.forgejo import secret_copy
from cluster.cdk8s.gitlab.app import WEB
from cluster.cdk8s.haku_gitlab_ci import egress_gateway, runner_config
from cluster.cdk8s.helm import helm_release, https_helm_repository
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy

# Staging egress's interception CA Bundle, named where it is defined.
from cluster.cdk8s.public_coder import egress as public_coder_egress
from cluster.cdk8s.service_ref import Pods

NAME = "haku-gitlab-ci"
NAMESPACE = NAME
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"

_MANAGER = "haku-gitlab-runner"
_JOB_ACCOUNT = "haku-gitlab-job"
# Written by tf/gitops/gitlab and reflected here; the chart reads `runner-token`.
_RUNNER_TOKEN_SECRET = "haku-gitlab-runner"
# haku's Forgejo login, which jobs push the `haku/*` images to the Forgejo registry with.
_FORGEJO_SECRET = "haku-forgejo-git"
# The job Pods, which the egress relay admits.
JOB_PODS = Pods(namespace=NAMESPACE, labels=(("app.kubernetes.io/name", _JOB_ACCOUNT),))
_GITLAB_URL = f"http://{WEB.authority}"
# Paths haku-state's CI scripts read.
_CA_DIR = "/egress-proxy-ca"
_CA_FILE = f"{_CA_DIR}/ca-certificates.crt"
_FORGEJO_CREDENTIALS_DIR = "/run/secrets/haku-forgejo"
# On an emptyDir: Bazel's output base, disk and repository caches live under ~/.cache.
_HOME = "/home/ci"
# Job images run as this UID, which most have no passwd entry for; Bazel needs $USER then.
_JOB_UID = 1000
_JOB_TIMEOUT_SECONDS = 3600
# The job image when `.gitlab-ci.yml` names none.
_DEFAULT_IMAGE = "catthehacker/ubuntu@sha256:c58e2b364da03b0c804c7d660f2ecbedf2f221a382b9baa0b344b0144780ff43"
_EGRESS = egress_gateway.service(NAMESPACE)
_ENVIRONMENT = {
    "HOME": _HOME,
    "USER": "ci",
    "HTTP_PROXY": f"http://{_EGRESS.authority}",
    "HTTPS_PROXY": f"http://{_EGRESS.authority}",
    # In-cluster GitLab, Forgejo (Git, registry) and oci-cache stay direct, as do the public
    # cluster Gateway names: those land on Cilium Gateway nodes, and through a proxy a DNS
    # round-robin can send the proxy Pod to its own node's Gateway, which Cilium answers with Envoy
    # "Access denied" for this policy-constrained identity. Wildcard and suffix forms, because
    # NO_PROXY matching differs by client.
    "NO_PROXY": "127.0.0.1,localhost,*.allegedly.works,.allegedly.works,.svc.cluster.local,10.0.0.0/8",
    # Kubernetes volumes cannot mount one ConfigMap twice, so the CA is not overlaid onto the
    # system bundle; these cover curl, git, Go, Python and Node.
    **dict.fromkeys(
        ("SSL_CERT_FILE", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO", "REQUESTS_CA_BUNDLE", "NODE_EXTRA_CA_CERTS", "PIP_CERT"),
        _CA_FILE,
    ),
    "HAKU_FORGEJO_CREDENTIALS": _FORGEJO_CREDENTIALS_DIR,
}
_NO_PRIVILEGE = runner_config.ContainerSecurityContext(
    allow_privilege_escalation=False, capabilities=runner_config.Capabilities(drop=["ALL"])
)


def _config() -> runner_config.Config:
    return runner_config.Config(
        runners=[
            runner_config.Runner(
                executor="kubernetes",
                clone_url=_GITLAB_URL,
                # Matches the manager's `concurrent`, so a pipeline's jobs start together.
                request_concurrency=4,
                environment=[f"{name}={value}" for name, value in _ENVIRONMENT.items()],
                # Bazel test output on failure exceeds the 4 MiB default.
                output_limit=16384,
                kubernetes=runner_config.Kubernetes(
                    namespace=NAMESPACE,
                    image=_DEFAULT_IMAGE,
                    privileged=False,
                    service_account=_JOB_ACCOUNT,
                    automount_service_account_token=False,
                    # A first pull of the job image on a node takes minutes.
                    poll_timeout=600,
                    # haku-state's Bazel builds fit in these.
                    cpu_request="500m",
                    cpu_limit="3",
                    memory_request="1Gi",
                    memory_limit="6Gi",
                    helper_cpu_request="50m",
                    helper_memory_request="128Mi",
                    helper_memory_limit="512Mi",
                    service_cpu_request="100m",
                    service_memory_request="256Mi",
                    service_memory_limit="1Gi",
                    # Not overridable from `.gitlab-ci.yml`: the relay admits job Pods by this label.
                    pod_labels=JOB_PODS.selector,
                    # Prefer hil-ovh, beside GitLab and the registry; home and roaming nodes are
                    # overflow (README, Placement). Control planes keep their NoSchedule taint.
                    node_tolerations={
                        f"{node_scheduling.ROAMING_TOLERATION.key}={node_scheduling.ROAMING_TOLERATION.value}": str(
                            node_scheduling.ROAMING_TOLERATION.effect
                        )
                    },
                    affinity=runner_config.Affinity(
                        node_affinity=runner_config.NodeAffinity(
                            preferred_during_scheduling_ignored_during_execution=[
                                runner_config.PreferredSchedulingTerm(
                                    weight=100,
                                    preference=runner_config.NodeSelectorTerm(
                                        match_expressions=[
                                            runner_config.NodeSelectorRequirement(
                                                key=node_scheduling.ZONE_LABEL,
                                                operator="In",
                                                values=[node_scheduling.HIL_OVH_ZONE],
                                            )
                                        ]
                                    ),
                                )
                            ]
                        )
                    ),
                    pod_security_context=runner_config.PodSecurityContext(
                        run_as_non_root=True, run_as_user=_JOB_UID, run_as_group=_JOB_UID, fs_group=_JOB_UID
                    ),
                    build_container_security_context=_NO_PRIVILEGE,
                    helper_container_security_context=_NO_PRIVILEGE,
                    service_container_security_context=_NO_PRIVILEGE,
                    volumes=runner_config.Volumes(
                        # Agentplane egress's interception trust bundle, which trust-manager writes
                        # into this namespace (an external workload namespace of agentplane/staging.py).
                        config_map=[
                            runner_config.ConfigMapVolume(
                                name=public_coder_egress.CA_BUNDLE_NAME, mount_path=_CA_DIR, read_only=True
                            )
                        ],
                        # Every job gets it, as every haku-state Forgejo workflow gets its secrets.
                        secret=[
                            runner_config.SecretVolume(
                                name=_FORGEJO_SECRET, mount_path=_FORGEJO_CREDENTIALS_DIR, read_only=True
                            )
                        ],
                        empty_dir=[runner_config.EmptyDirVolume(name="home", mount_path=_HOME)],
                    ),
                ),
            )
        ]
    )


def _add_network_policies(chart: Chart) -> None:
    """All external egress goes through the relay to Agentplane egress, whose PolicySet
    haku-gitlab-ci-build-fetch admits the dependency hosts. Cluster-internal ports are GitLab's
    workhorse (8181, clone and artifacts), Forgejo (3000), oci-cache (5000: Cilium matches a
    `toEntities: cluster` rule against the backend targetPort, not the Service port 80) and the
    public Gateway names (80, 443)."""
    cilium.force_proxy_egress(
        chart,
        "force-proxy-egress",
        name=f"{NAME}-force-proxy-egress",
        namespaces=[NAMESPACE],
        proxy=_EGRESS,
        cluster_ports=[80, 443, 3000, 5000, WEB.pod_port],
        kube_apiserver=False,
    )
    # Additive: only the manager, which creates the job Pods, reaches the API server.
    NetworkPolicy(
        chart,
        "manager-api",
        metadata=ApiObjectMetadata(name=f"{_MANAGER}-api", namespace=NAMESPACE),
        endpoint_selector={"io.cilium.k8s.policy.serviceaccount": _MANAGER},
        egress=[EgressRule.to_entities(Entity.KUBE_APISERVER, ports=[443, 6443])],
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(
        chart,
        "namespace",
        name=NAMESPACE,
        # Job resources are set in the runner config; no VPA recommendations wanted.
        vpa=Vpa.DISABLED,
        # Nothing here is privileged, and no job can ask to be.
        labels={"pod-security.kubernetes.io/enforce": "baseline"},
    )
    _add_network_policies(chart)
    ServiceAccount(
        chart, "job-account", metadata=ApiObjectMetadata(name=_JOB_ACCOUNT, namespace=NAMESPACE), automount_token=False
    )
    secret_copy.secret_copy(chart, _FORGEJO_SECRET, reader=secret_copy.reader(chart, NAMESPACE))
    helm_release(
        chart,
        _MANAGER,
        NAMESPACE,
        repository=https_helm_repository(chart, "gitlab-runner", NAMESPACE, url="https://charts.gitlab.io"),
        chart="gitlab-runner",
        # Keep in step with cluster/cdk8s/gitlab/runner.py.
        version="0.95.1",
        interval="15m",
        timeout="10m",
        values={
            "gitlabUrl": _GITLAB_URL,
            "concurrent": 4,
            "checkInterval": 5,
            # The chart execs the runner under dumb-init without rewriting signals, and the runner
            # treats SIGTERM as a forceful shutdown that aborts running jobs. So on any stop
            # (rollout, eviction, drain) preStop sends SIGQUIT, the runner's graceful shutdown: no
            # new jobs, exit once the running ones finish. The kubelet's SIGTERM follows only then,
            # or after the grace period, which is above the job timeout. Replacing the chart's
            # preStop also drops its `unregister --all-runners`, which would deregister this
            # manager while its jobs still run.
            "deploymentLifecycle": {
                "preStop": {
                    "exec": {
                        "command": [
                            "/bin/sh",
                            "-c",
                            "kill -QUIT 1; while pgrep 'gitlab.*runner' >/dev/null; do sleep 5; done",
                        ]
                    }
                }
            },
            "terminationGracePeriodSeconds": _JOB_TIMEOUT_SECONDS + 600,
            # Its own Role in this namespace; job Pods run as `_JOB_ACCOUNT`, without a token.
            "rbac": {"create": True, "clusterWideAccess": False},
            "serviceAccount": {"create": True, "name": _MANAGER},
            "runners": {"secret": _RUNNER_TOKEN_SECRET, "config": _config().to_toml()},
            "nodeSelector": node_scheduling.HIL_OVH_NODE_SELECTOR,
            "resources": {"requests": {"cpu": "50m", "memory": "128Mi"}, "limits": {"memory": "512Mi"}},
            "securityContext": {
                "allowPrivilegeEscalation": False,
                "readOnlyRootFilesystem": False,
                "runAsNonRoot": True,
                "capabilities": {"drop": ["ALL"]},
            },
        },
    )
    return chart


def haku_gitlab_ci(
    chart: Chart, directory: RenderedDirectory, *, runner_chart: Chart, external_secrets_operator: Kustomization
) -> Kustomization:
    return flux_kustomization(
        chart,
        NAME,
        directory,
        timeout="10m",
        wait=None,
        health_checks=health_checks(runner_chart, ["HelmRelease"]),
        depends_on=flux_kustomization_depends_on_many(external_secrets_operator),
    )
