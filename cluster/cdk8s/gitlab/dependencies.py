"""GitLab and Praefect databases, Valkey, and dedicated SeaweedFS buckets.

ESO converts the operator-owned credential Secrets into Rails Fog, registry, and
Toolbox s3cmd configuration. It owns only the derived Secrets, never the S3 keys.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart, Size
from cdk8s_plus_34 import Cpu, k8s
from cnpg_cluster_crds.io.cnpg.postgresql import (
    ClusterSpecManaged,
    ClusterSpecManagedRoles,
    ClusterSpecManagedRolesPasswordSecret,
)
from cnpg_database_crds.io.cnpg.postgresql import DatabaseSpecExtensions, DatabaseSpecExtensionsEnsure
from external_secrets_crds.io.external_secrets import (
    ExternalSecretSpecTargetCreationPolicy,
    ExternalSecretSpecTargetTemplate,
    ExternalSecretSpecTargetTemplateEngineVersion,
)

from cluster.cdk8s import piraeus_storage
from cluster.cdk8s.cnpg import backup, cluster
from cluster.cdk8s.cnpg.role_credentials import mint_db_role_secret
from cluster.cdk8s.external_secrets.kubernetes_store import secret_store
from cluster.cdk8s.gitlab import app
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.providers.external_secrets.external_secret import ExternalSecret, SecretStoreRef, remote_data
from cluster.cdk8s.seaweedfs import s3
from cluster.cdk8s.seaweedfs.endpoints import S3_AUTHORITY, S3_HTTP_URL
from cluster.cdk8s.valkey import valkey_instance

OUTPUT_DIR = f"{GENERATED_ROOT}/gitlab/dependencies"
_SECRET_STORE = "gitlab-s3-credentials"
_SECRET_READER = "gitlab-s3-secret-reader"


def _databases(chart: Chart) -> None:
    for id, secret, role in (
        ("praefect-password", app.PRAEFECT_PASSWORD, app.PRAEFECT_DATABASE),
        ("registry-password", app.REGISTRY_PASSWORD, app.REGISTRY_DATABASE),
    ):
        mint_db_role_secret(chart, id, name=secret.name, cluster=app.GITLAB_DB, role=role, database=role)
    postgres = cluster.cluster(
        chart,
        "gitlab-cluster",
        ref=app.GITLAB_DB,
        profile=cluster.OVH_PIRAEUS_SSD,
        size="25Gi",
        resize_in_use_volumes=False,
        instances=2,
        image_name="ghcr.io/cloudnative-pg/postgresql:18.7-system-trixie",
        initdb=cluster.same_owner_initdb(app.GITLAB_DATABASE),
        managed=ClusterSpecManaged(
            roles=[
                ClusterSpecManagedRoles(
                    name=role, login=True, password_secret=ClusterSpecManagedRolesPasswordSecret(name=secret.name)
                )
                for role, secret in (
                    (app.PRAEFECT_DATABASE, app.PRAEFECT_PASSWORD),
                    (app.REGISTRY_DATABASE, app.REGISTRY_PASSWORD),
                )
            ]
        ),
        wal_archive=True,
        resources=cluster.resource_requests(cpu_millis=750, memory_mib=1280),
    )
    backup.CnpgBackup(
        chart,
        "gitlab-backup",
        ref=app.GITLAB_DB,
        retention="30d",
        adopt_existing=False,
        instance_sidecar_configuration=backup.sidecar_resource_requests(cpu_millis=250, memory_mib=160),
    )
    for database in (app.PRAEFECT_DATABASE, app.REGISTRY_DATABASE):
        cluster.Database(
            chart,
            f"{database}-database",
            metadata=ApiObjectMetadata(name=database, namespace=app.NAMESPACE),
            cluster=postgres,
            name=database,
            owner=database,
        )
    # Adopt the bootstrap-created database so CNPG installs and keeps these extensions.
    # Retain prevents deleting the Database CR from deleting GitLab's data.
    cluster.Database(
        chart,
        "gitlab-extensions",
        metadata=ApiObjectMetadata(name="gitlab-extensions", namespace=app.NAMESPACE),
        cluster=postgres,
        name=app.GITLAB_DATABASE,
        owner=app.GITLAB_DATABASE,
        extensions=[
            DatabaseSpecExtensions(name=name, ensure=DatabaseSpecExtensionsEnsure.PRESENT)
            for name in ("amcheck", "pg_trgm", "btree_gist")
        ],
    )


def _valkey(chart: Chart) -> None:
    valkey_instance(
        chart,
        name=app.VALKEY,
        namespace=app.NAMESPACE,
        description="GitLab cache, sessions, and Sidekiq queues on the OVH workers.",
        memory_request=Size.mebibytes(512),
        cpu_limit=Cpu.units(2),
        memory_limit=Size.gibibytes(2),
        max_memory_percent_of_limit=75,
        storage_class=piraeus_storage.HDD_LOCAL,
        storage_size=Size.gibibytes(5),
    )


def _secret_store(chart: Chart, *, source_secrets: list[str]) -> None:
    reader = k8s.KubeServiceAccount(
        chart, "s3-reader", metadata=k8s.ObjectMeta(name=_SECRET_READER, namespace=app.NAMESPACE)
    )
    k8s.KubeRole(
        chart,
        "s3-reader-role",
        metadata=k8s.ObjectMeta(name=_SECRET_READER, namespace=app.NAMESPACE),
        rules=[k8s.PolicyRule(api_groups=[""], resources=["secrets"], resource_names=source_secrets, verbs=["get"])],
    )
    k8s.KubeRoleBinding(
        chart,
        "s3-reader-binding",
        metadata=k8s.ObjectMeta(name=_SECRET_READER, namespace=app.NAMESPACE),
        role_ref=k8s.RoleRef(api_group="rbac.authorization.k8s.io", kind="Role", name=_SECRET_READER),
        subjects=[k8s.Subject(kind="ServiceAccount", name=_SECRET_READER, namespace=app.NAMESPACE)],
    )
    secret_store(
        chart, "s3-secret-store", metadata=ApiObjectMetadata(name=_SECRET_STORE, namespace=app.NAMESPACE), reader=reader
    )


def _object_storage(chart: Chart) -> None:
    buckets: list[tuple[str, str, s3.PrivateBucket]] = []
    for feature, name in [*app.OBJECT_BUCKETS.items(), ("registry", app.REGISTRY_BUCKET)]:
        bucket = s3.PrivateBucket(
            chart,
            f"{feature}-bucket",
            name=name,
            tenant=app.NAMESPACE,
            adopt_existing=False,
            description=f"GitLab {feature} objects; retained when its Kubernetes owner is removed.",
            additional_read_write_identities=[app.BACKUP_BUCKET],
        )
        buckets.append((feature, name, bucket))
    backup_bucket = s3.PrivateBucket(
        chart,
        "backup-bucket",
        name=app.BACKUP_BUCKET,
        tenant=app.NAMESPACE,
        adopt_existing=False,
        description="Full GitLab backup archives; retained when its Kubernetes owner is removed.",
    )
    s3.PrivateBucket(
        chart,
        "backup-tmp-bucket",
        name=app.BACKUP_TMP_BUCKET,
        tenant=app.NAMESPACE,
        adopt_existing=False,
        description="Temporary GitLab restore objects; retained when its Kubernetes owner is removed.",
        additional_read_write_identities=[app.BACKUP_BUCKET],
    )
    _secret_store(
        chart,
        source_secrets=[
            *(bucket.access_key.secret.name for _, _, bucket in buckets),
            backup_bucket.access_key.secret.name,
        ],
    )
    for feature, name, bucket in buckets:
        if feature == "registry":
            key = "config"
            contents = (
                "s3_v2:\n"
                "  accesskey: '{{ .access_key }}'\n"
                "  secretkey: '{{ .secret_key }}'\n"
                "  region: us-east-1\n"
                f"  regionendpoint: {S3_HTTP_URL}\n"
                f"  bucket: {name}\n"
                "  pathstyle: true\n"
                "  checksum_disabled: true\n"
                # 2026-12-16: the default 100 concurrent 32 MiB part copies per blob commit overran the HDD volume
                # servers' -concurrentUploadLimitMB=256 (seaweedfs/cluster.py; 3 servers, 768 MiB) and failed 1-2 GiB
                # layer pushes: SeaweedFS answers the volume's 503 with a 500, not SlowDown (seaweedfs/seaweedfs#13996).
                # 4 caps one commit at 128 MiB in flight. Tracking: #25277.
                "  multipartcopymaxconcurrency: 4\n"
                # Omit the driver's default ACL; SeaweedFS requires WriteAcp for explicit ACLs.
                "  objectownership: true\n"
                "redirect:\n"
                "  disable: true\n"
            )
        else:
            key = "connection"
            contents = (
                "provider: AWS\n"
                "region: us-east-1\n"
                "aws_access_key_id: '{{ .access_key }}'\n"
                "aws_secret_access_key: '{{ .secret_key }}'\n"
                f"endpoint: {S3_HTTP_URL}\n"
                "path_style: true\n"
                "aws_signature_version: 4\n"
            )
        ExternalSecret(
            chart,
            f"{feature}-connection",
            metadata=ApiObjectMetadata(name=f"{name}-connection", namespace=app.NAMESPACE),
            refresh_interval="1h",
            secret_store_ref=SecretStoreRef.namespaced(_SECRET_STORE),
            data=[
                remote_data(bucket.access_key.secret.name, bucket.access_key.key, secret_key="access_key"),
                remote_data(bucket.secret_key.secret.name, bucket.secret_key.key, secret_key="secret_key"),
            ],
            creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
            template=ExternalSecretSpecTargetTemplate(
                engine_version=ExternalSecretSpecTargetTemplateEngineVersion.V2, data={key: contents}
            ),
        )
    # Toolbox uses s3cmd for backup-utility. Its single identity can read and write
    # every GitLab data bucket, including registry and the restore staging bucket.
    ExternalSecret(
        chart,
        "backup-s3cfg",
        metadata=ApiObjectMetadata(name=app.BACKUP_S3CFG_SECRET, namespace=app.NAMESPACE),
        refresh_interval="1h",
        secret_store_ref=SecretStoreRef.namespaced(_SECRET_STORE),
        data=[
            remote_data(backup_bucket.access_key.secret.name, backup_bucket.access_key.key, secret_key="access_key"),
            remote_data(backup_bucket.secret_key.secret.name, backup_bucket.secret_key.key, secret_key="secret_key"),
        ],
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
        template=ExternalSecretSpecTargetTemplate(
            engine_version=ExternalSecretSpecTargetTemplateEngineVersion.V2,
            data={
                "config": (
                    "[default]\n"
                    "access_key = {{ .access_key }}\n"
                    "secret_key = {{ .secret_key }}\n"
                    "bucket_location = us-east-1\n"
                    f"host_base = {S3_AUTHORITY}\n"
                    f"host_bucket = {S3_AUTHORITY}\n"
                    "use_https = False\n"
                    "signature_v2 = False\n"
                    "multipart_chunk_size_mb = 128\n"
                    "preserve_attrs = False\n"
                )
            },
        ),
    )


def chart(app_instance: App) -> Chart:
    chart = Chart(app_instance, f"{app.NAME}-dependencies", disable_resource_name_hashes=True)
    _databases(chart)
    _valkey(chart)
    _object_storage(chart)
    return chart
