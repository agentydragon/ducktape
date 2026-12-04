"""Spike S3 identities and credentials kept through bucket finalization."""

from cdk8s import App, Chart
from seaweed_s3credentials_crds.com.seaweedfs.seaweed import S3CredentialsSpecReclaimPolicy
from seaweed_s3identity_crds.com.seaweedfs.seaweed import S3IdentitySpecReclaimPolicy

from cluster.cdk8s.gitlab_spike import app
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.seaweedfs import s3

OUTPUT_DIR = f"{GENERATED_ROOT}/gitlab-spike/dependencies"


def chart(app_instance: App) -> Chart:
    chart = Chart(app_instance, f"{app.NAME}-dependencies", disable_resource_name_hashes=True)
    for feature, name in [*app.OBJECT_BUCKETS.items(), ("registry", app.REGISTRY_BUCKET)]:
        _identity(chart, name, f"GitLab spike {feature} objects.")
    _identity(chart, app.BACKUP_BUCKET, "Full GitLab backup archives.")
    _identity(chart, app.BACKUP_TMP_BUCKET, "Temporary GitLab restore objects.")
    _identity(
        chart,
        f"{app.NAMESPACE}-db-backups",
        f"Private CNPG physical backups and WAL archive for {app.NAMESPACE}/{app.GITLAB_DB.name}.",
    )
    return chart


def _identity(chart: Chart, name: str, description: str) -> None:
    s3.identity(
        chart,
        f"{name}-identity",
        name=name,
        namespace=app.NAMESPACE,
        description=description,
        reclaim_policy=S3IdentitySpecReclaimPolicy.DELETE,
    )
    s3.credentials(
        chart,
        f"{name}-credentials",
        identity=name,
        namespace=app.NAMESPACE,
        secret=f"{name}-s3-credentials",
        key_fields=s3.AWS_ENV_KEY_FIELDS,
        reclaim_policy=S3CredentialsSpecReclaimPolicy.DELETE,
    )
