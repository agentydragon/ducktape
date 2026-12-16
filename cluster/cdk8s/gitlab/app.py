"""GitLab chart: three independent Gitaly disks behind Praefect."""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from flux_helm.io.fluxcd.toolkit.helm import (
    HelmReleaseSpecInstall,
    HelmReleaseSpecInstallRemediation,
    HelmReleaseSpecPostRenderers,
    HelmReleaseSpecPostRenderersKustomize,
    HelmReleaseSpecPostRenderersKustomizePatches,
    HelmReleaseSpecPostRenderersKustomizePatchesTarget,
    HelmReleaseSpecUpgrade,
    HelmReleaseSpecUpgradeRemediation,
    HelmReleaseSpecValuesFrom,
    HelmReleaseSpecValuesFromKind,
)
from flux_receiver_crds.io.fluxcd.toolkit.notification import (
    Receiver,
    ReceiverSpec,
    ReceiverSpecSecretRef,
    ReceiverSpecType,
)

from cluster.cdk8s import node_scheduling, piraeus_storage
from cluster.cdk8s.cilium import tcp_listener
from cluster.cdk8s.cnpg import cluster
from cluster.cdk8s.forgejo_registry import image_automation
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.helm import helm_release, https_helm_repository
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import VPA_UPDATE_MODE_LABEL, Vpa
from cluster.cdk8s.platform_sessions import remote
from cluster.cdk8s.providers.flux.notification import ReceiverResource
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.vpa_policy import (
    VPA_RESOURCE_POLICY_ANNOTATION,
    ContainerPolicy,
    ControlledValues,
    resource_policy_annotation,
)

NAME = "gitlab"
NAMESPACE = NAME
OUTPUT_DIR = f"{GENERATED_ROOT}/gitlab/app"
HOSTNAME = "gitlab.allegedly.works"
REGISTRY_HOSTNAME = "registry-gitlab.allegedly.works"
CHART_VERSION = "10.6.3"  # GitLab 19.6.2.
_SHELL_CPU_REQUEST = "23m"  # CPU request measured on the GitLab Shell pods.

GITLAB_DB = cluster.PostgresRef.generated(name="gitlab-db", namespace=NAMESPACE)
PRAEFECT_PASSWORD = SecretRef(namespace=NAMESPACE, name="praefect-db-credentials")
GITLAB_DATABASE = "gitlabhq_production"
PRAEFECT_DATABASE = "praefect"
REGISTRY_PASSWORD = SecretRef(namespace=NAMESPACE, name="registry-db-credentials")
REGISTRY_DATABASE = "registry"
VALKEY = "gitlab-valkey"
OIDC = SecretRef(namespace=NAMESPACE, name="gitlab-oidc").key("provider")
ROOT_PASSWORD = SecretRef(namespace=NAMESPACE, name="gitlab-root-password").key("password")
BOOTSTRAP_TOKEN = SecretRef(namespace=NAMESPACE, name="gitlab-bootstrap-token").key("token")
BOOTSTRAP_CONFIG_MAP = "gitlab-bootstrap"

# Separate buckets preserve GitLab's per-feature backup/restore semantics. Each has its own
# SeaweedFS identity and chart connection Secret, created in dependencies.py.
OBJECT_BUCKETS = {
    "lfs": "gitlab-lfs",
    "artifacts": "gitlab-artifacts",
    "uploads": "gitlab-uploads",
    "packages": "gitlab-packages",
}
REGISTRY_BUCKET = "gitlab-registry"
BACKUP_BUCKET = "gitlab-backups"
BACKUP_TMP_BUCKET = "gitlab-backup-tmp"
BACKUP_S3CFG_SECRET = "gitlab-backups-s3cfg"
# tf/gitops/gitlab writes both Secrets and derives the notification URL's path from this
# Receiver's token, name and namespace; keep the names in sync with it.
REGISTRY_RECEIVER = "registry"
REGISTRY_WEBHOOK_SECRET = "gitlab-registry-webhook"
REGISTRY_NOTIFICATIONS_SECRET = "gitlab-registry-notifications"

WEB = ServiceRef(
    name=f"{NAME}-webservice-default",
    port=Port(name="http-workhorse", number=8181),
    pods=Pods(namespace=NAMESPACE, labels=(("app", "webservice"), ("release", NAME))),
)
REGISTRY = ServiceRef(
    name=f"{NAME}-registry",
    port=Port(name="http-registry", number=5000),
    pods=Pods(namespace=NAMESPACE, labels=(("app", "registry"), ("release", NAME))),
)
SSH = ServiceRef(
    name=f"{NAME}-gitlab-shell",
    # global.shell.port also sets the chart's Service port; its Pod target stays 2222.
    port=Port(name="ssh", number=2223),
    pods=Pods(namespace=NAMESPACE, labels=(("app", "gitlab-shell"), ("release", NAME))),
)


def _vpa_annotations(*policies: ContainerPolicy, mode: Vpa = Vpa.INITIAL) -> dict[str, str]:
    return {
        VPA_UPDATE_MODE_LABEL: mode,
        VPA_RESOURCE_POLICY_ANNOTATION: resource_policy_annotation(
            *policies, ContainerPolicy(controlled_values=ControlledValues.REQUESTS_ONLY, mode="Off"), compact=True
        ),
    }


def _values() -> dict[str, object]:
    rollout_strategy = {"type": "RollingUpdate", "rollingUpdate": {"maxSurge": 1, "maxUnavailable": 0}}
    app_config = {
        feature: {
            "enabled": True,
            "bucket": bucket,
            "connection": {"secret": f"{bucket}-connection", "key": "connection"},
        }
        for feature, bucket in OBJECT_BUCKETS.items()
    }
    app_config["omniauth"] = {
        "enabled": True,
        # Terraform creates the user and identity before its first sign-in.
        "allowSingleSignOn": False,
        "blockAutoCreatedUsers": True,
        "providers": [{"secret": OIDC.secret.name, "key": OIDC.key}],
    }
    app_config["initialDefaults"] = {"signupEnabled": False}
    app_config["object_store"] = {"enabled": False}  # Per-feature credentials have separate IAM grants.
    app_config["backups"] = {
        "bucket": BACKUP_BUCKET,
        "tmpBucket": BACKUP_TMP_BUCKET,
        "objectStorage": {"backend": "s3"},
    }
    return {
        "global": {
            "hosts": {
                "domain": "allegedly.works",
                "gitlab": {"name": HOSTNAME},
                "registry": {"name": REGISTRY_HOSTNAME},
                "ssh": HOSTNAME,
            },
            "gatewayApi": {
                "enabled": False,
                "installEnvoy": False,
                "configureEnvoy": False,
                "configureCertmanager": False,
            },
            "ingress": {"enabled": False, "configureCertmanager": False},
            "initialRootPassword": {"secret": ROOT_PASSWORD.secret.name, "key": ROOT_PASSWORD.key},
            "shell": {"port": 2223},
            "psql": {
                "host": GITLAB_DB.rw.host,
                "port": GITLAB_DB.rw.port.number,
                "username": GITLAB_DATABASE,
                "database": GITLAB_DATABASE,
                "password": {"secret": GITLAB_DB.app_secret.name, "key": "password"},
            },
            "redis": {"host": f"{VALKEY}-master.{NAMESPACE}.svc", "port": 6379, "auth": {"enabled": False}},
            "praefect": {
                "enabled": True,
                "replaceInternalGitaly": True,
                "virtualStorages": [{"name": "default", "gitalyReplicas": 3, "defaultReplicationFactor": 3}],
                "dbSecret": {"secret": PRAEFECT_PASSWORD.name, "key": "password"},
                "psql": {
                    "host": GITLAB_DB.rw.host,
                    "port": GITLAB_DB.rw.port.number,
                    "user": PRAEFECT_DATABASE,
                    "dbName": PRAEFECT_DATABASE,
                    "sslMode": "disable",
                },
            },
            "registry": {"bucket": REGISTRY_BUCKET},
            "kas": {"enabled": False},
            "appConfig": app_config,
            "nodeSelector": dict(node_scheduling.HIL_OVH_NODE_SELECTOR),
        },
        "installCertmanager": False,
        "prometheus": {"install": False},
        "gitlab-runner": {"install": False},
        "registry": {
            "hpa": {"minReplicas": 1, "maxReplicas": 1},
            "storage": {"secret": f"{REGISTRY_BUCKET}-connection", "key": "config"},
            # Tags are listed from PostgreSQL instead of the bucket, where SeaweedFS lists deleted tags
            # for minutes until it cleans up their emptied directories; this also enables online GC.
            "database": {
                "enabled": True,
                "host": GITLAB_DB.rw.host,
                "port": GITLAB_DB.rw.port.number,
                "user": REGISTRY_DATABASE,
                "name": REGISTRY_DATABASE,
                "password": {"secret": REGISTRY_PASSWORD.name, "key": "password"},
                "sslmode": "disable",
            },
            # Spread pods of the same ReplicaSet across eligible hosts.
            "topologySpreadConstraints": [node_scheduling.hostname_spread(REGISTRY.pods.selector, min_domains=None)],
            "deployment": {
                "strategy": rollout_strategy,
                "annotations": _vpa_annotations(
                    # Registry's HPA uses CPU utilization, which depends on the request.
                    ContainerPolicy.memory_requests_only(
                        "registry", cpu_request="50m", memory_floor="96Mi", memory_limit="128Mi"
                    ),
                    mode=Vpa.AUTO,
                ),
            },
        },
        "gitlab": {
            "gitlab-exporter": {
                "deployment": {
                    "annotations": _vpa_annotations(ContainerPolicy.cpu_and_memory_requests_only("gitlab-exporter"))
                }
            },
            "gitlab-shell": {
                "minReplicas": 1,
                "maxReplicas": 1,
                # Keep the current CPU share in the template while the HPA owns CPU.
                # The init containers already reserve 50m, so the Pod request stays at 50m.
                "resources": {"requests": {"cpu": _SHELL_CPU_REQUEST}},
                "deployment": {
                    "strategy": rollout_strategy,
                    "annotations": _vpa_annotations(
                        ContainerPolicy.memory_requests_only("gitlab-shell", cpu_request=_SHELL_CPU_REQUEST),
                        mode=Vpa.AUTO,
                    ),
                },
            },
            "gitaly": {
                "nodeSelector": {**node_scheduling.HIL_OVH_NODE_SELECTOR, node_scheduling.CONTROL_PLANE_TAINT_KEY: ""},
                "tolerations": [node_scheduling.CONTROL_PLANE_TOLERATION],
                "persistence": {
                    "enabled": True,
                    "storageClass": piraeus_storage.SSD_LOCAL,
                    "accessMode": "ReadWriteOnce",
                    "size": "50Gi",
                },
                "antiAffinity": "hard",
                "affinity": {"podAntiAffinity": {"topologyKey": "kubernetes.io/hostname"}},
                # The chart's cgroup init container needs a writable host cgroup mount. Local
                # Gitaly process isolation stays off until Talos policy and mount support are proven.
                "cgroups": {"enabled": False},
            },
            "praefect": {
                "replicas": 3,
                "antiAffinity": "hard",
                "affinity": {"podAntiAffinity": {"topologyKey": "kubernetes.io/hostname"}},
            },
            "webservice": {
                "minReplicas": 1,
                "maxReplicas": 1,
                "workerProcesses": 1,
                "deployment": {
                    "strategy": rollout_strategy,
                    "startupProbe": {
                        "httpGet": {"path": "/-/liveness", "port": 8080},
                        "periodSeconds": 5,
                        "timeoutSeconds": 5,
                        # Cold Rails startup was still loading when the 5-minute probe killed it.
                        "failureThreshold": 180,
                    },
                },
            },
            "sidekiq": {
                "minReplicas": 1,
                "maxReplicas": 1,
                "concurrency": 10,
                # Cold Rails startup exceeded the five-minute liveness delay on HDD workers.
                "livenessProbe": {"initialDelaySeconds": 900},
                "deployment": {
                    "strategy": rollout_strategy,
                    "annotations": _vpa_annotations(
                        ContainerPolicy.cpu_and_memory_requests_only(
                            "sidekiq", cpu_floor="25m", memory_floor="3Gi", memory_ceiling="4Gi"
                        ),
                        mode=Vpa.AUTO,
                    ),
                },
            },
            "toolbox": {
                "backups": {
                    "cron": {
                        "enabled": True,
                        "schedule": "17 5 * * *",
                        "timeZone": "Etc/UTC",
                        "concurrencyPolicy": "Forbid",
                        "extraArgs": "--maximum-backups 30",
                    },
                    "objectStorage": {"backend": "s3", "config": {"secret": BACKUP_S3CFG_SECRET, "key": "config"}},
                    # Dumps the registry's tag index beside its blobs; the role owns the database.
                    "registry": {
                        "database": {
                            "backupUser": REGISTRY_DATABASE,
                            "restoreUser": REGISTRY_DATABASE,
                            "password": {
                                "secret": REGISTRY_PASSWORD.name,
                                "backupPasswordKey": "password",
                                "restorePasswordKey": "password",
                            },
                        }
                    },
                },
                # GitLab renders these with `tpl` as YAML text, not a values list.
                "extraVolumes": (
                    "- name: gitlab-bootstrap\n"
                    f"  configMap:\n    name: {BOOTSTRAP_CONFIG_MAP}\n"
                    "- name: gitlab-token\n"
                    f"  secret:\n    secretName: {BOOTSTRAP_TOKEN.secret.name}\n"
                ),
                "extraVolumeMounts": (
                    "- name: gitlab-bootstrap\n  mountPath: /opt/gitlab-bootstrap\n  readOnly: true\n"
                    "- name: gitlab-token\n  mountPath: /opt/gitlab-token\n  readOnly: true\n"
                ),
            },
        },
    }


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    helm_release(
        chart,
        NAME,
        NAMESPACE,
        repository=https_helm_repository(chart, NAME, NAMESPACE, url="https://charts.gitlab.io"),
        chart="gitlab",
        version=CHART_VERSION,
        interval="15m",
        timeout="30m",
        install=HelmReleaseSpecInstall(remediation=HelmReleaseSpecInstallRemediation(retries=-1)),
        upgrade=HelmReleaseSpecUpgrade(remediation=HelmReleaseSpecUpgradeRemediation(retries=3)),
        # The chart does not expose Deployment progressDeadlineSeconds. Its default
        # ten minutes expires before the bounded fifteen-minute startup probe.
        post_renderers=[
            HelmReleaseSpecPostRenderers(
                kustomize=HelmReleaseSpecPostRenderersKustomize(
                    patches=[
                        HelmReleaseSpecPostRenderersKustomizePatches(
                            target=HelmReleaseSpecPostRenderersKustomizePatchesTarget(
                                kind="Deployment", name=f"{NAME}-webservice-default"
                            ),
                            patch="apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: "
                            f"{NAME}-webservice-default\nspec:\n  progressDeadlineSeconds: 1800\n",
                        ),
                        HelmReleaseSpecPostRenderersKustomizePatches(
                            target=HelmReleaseSpecPostRenderersKustomizePatchesTarget(
                                kind="Deployment", name=f"{NAME}-sidekiq-all-in-1-v2"
                            ),
                            patch="apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: "
                            f"{NAME}-sidekiq-all-in-1-v2\nspec:\n  progressDeadlineSeconds: 1800\n",
                        ),
                    ]
                )
            )
        ],
        # The registry's push notification endpoint. Its URL path is the Receiver's only secret,
        # so it comes from a Secret, not committed values. Optional until OpenTofu first writes it.
        values_from=[
            HelmReleaseSpecValuesFrom(
                kind=HelmReleaseSpecValuesFromKind.SECRET,
                name=REGISTRY_NOTIFICATIONS_SECRET,
                values_key="values.yaml",
                optional=True,
            )
        ],
        values=_values(),
    )
    # Generic because Flux has no receiver type for registry notifications. No `filter`: Flux
    # decodes only `application/json` bodies, and the registry sends its own events media type.
    Receiver(
        chart,
        "registry-receiver",
        metadata=ApiObjectMetadata(name=REGISTRY_RECEIVER, namespace=NAMESPACE),
        spec=ReceiverSpec(
            type=ReceiverSpecType.GENERIC,
            secret_ref=ReceiverSpecSecretRef(name=REGISTRY_WEBHOOK_SECRET),
            resources=[
                ReceiverResource.image_repository(name, namespace=image_automation.NAMESPACE)
                for name in (
                    *image_automation.GITLAB_IMAGES,
                    *image_automation.GITLAB_MAIN_IMAGES,
                    *remote.PROVIDER_IMAGES,
                )
            ],
        ),
    )
    https_route(
        chart,
        "web-route",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        hostnames=[HOSTNAME],
        backend=WEB,
        listener=None,
        timeout="900s",
    )
    https_route(
        chart,
        "registry-route",
        metadata=ApiObjectMetadata(name=f"{NAME}-registry", namespace=NAMESPACE),
        hostnames=[REGISTRY_HOSTNAME],
        backend=REGISTRY,
        listener=None,
        timeout="900s",
    )
    tcp_listener(chart, "ssh-listener", service=SSH)
    return chart
