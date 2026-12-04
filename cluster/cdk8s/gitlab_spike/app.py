"""References retained while the GitLab spike is retired."""

from cdk8s import App, Chart

from cluster.cdk8s.cnpg import cluster
from cluster.cdk8s.helm import https_helm_repository
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

NAME = "gitlab-spike"
NAMESPACE = NAME
RUNNER_NAMESPACE = "gitlab-spike-ci"
DEMO_NAMESPACE = "gitlab-spike-demo"
OUTPUT_DIR = f"{GENERATED_ROOT}/gitlab-spike/app"
HOSTNAME = "gitlab-spike.allegedly.works"
REGISTRY_HOSTNAME = "registry-gitlab-spike.allegedly.works"

GITLAB_DB = cluster.PostgresRef.generated(name="gitlab-db", namespace=NAMESPACE)
PRAEFECT_PASSWORD = SecretRef(namespace=NAMESPACE, name="praefect-db-credentials")
GITLAB_DATABASE = "gitlabhq_production"
PRAEFECT_DATABASE = "praefect"
VALKEY = "gitlab-valkey"
ROOT_PASSWORD = SecretRef(namespace=NAMESPACE, name="gitlab-root-password").key("password")
BOOTSTRAP_TOKEN = SecretRef(namespace=NAMESPACE, name="gitlab-bootstrap-token").key("token")
BOOTSTRAP_CONFIG_MAP = "gitlab-spike-bootstrap"

# Separate buckets preserve GitLab's per-feature backup/restore semantics. Each has its own
# SeaweedFS identity and chart connection Secret, created in dependencies.py.
OBJECT_BUCKETS = {
    "lfs": "gitlab-spike-lfs",
    "artifacts": "gitlab-spike-artifacts",
    "uploads": "gitlab-spike-uploads",
    "packages": "gitlab-spike-packages",
}
REGISTRY_BUCKET = "gitlab-spike-registry"
BACKUP_BUCKET = "gitlab-spike-backups"
BACKUP_TMP_BUCKET = "gitlab-spike-backup-tmp"
BACKUP_S3CFG_SECRET = "gitlab-spike-backups-s3cfg"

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


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    # Keep the chart source available while Flux uninstalls the pruned HelmRelease.
    https_helm_repository(chart, NAME, NAMESPACE, url="https://charts.gitlab.io")
    return chart
