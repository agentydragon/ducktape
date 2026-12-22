"""pg_squeeze on the shared Cluster: its extension image and the PostgreSQL operand it needs.

pg_squeeze rewrites a bloated table online and holds the table's exclusive lock only to swap in
the new files; VACUUM FULL holds it for the whole rewrite.
"""

from cnpg_cluster_crds.io.cnpg.postgresql import ClusterSpecPostgresqlExtensions, ClusterSpecPostgresqlExtensionsImage

from cluster.cdk8s.gitlab import image_automation

# PGDG's postgresql-18-squeeze 1.9.6 (//third_party/pg_squeeze) needs PostgreSQL 18.7 or newer.
POSTGRES_IMAGE = "ghcr.io/cloudnative-pg/postgresql:18.7-system-trixie@sha256:aa612272d7842711011a266d763111ff0ada3a61b7c040d1e6905654fdd5b0f5"
# The library and extension name. The library refuses to load unless it is preloaded, so
# CREATE EXTENSION fails on an instance started without it; CNPG's Database controller retries.
NAME = "pg_squeeze"
# Flux's kustomize image pins rewrite container images only: bump this reference by hand.
EXTENSION = ClusterSpecPostgresqlExtensions(
    name="pg-squeeze",
    image=ClusterSpecPostgresqlExtensionsImage(
        reference=f"{image_automation.GITLAB_REGISTRY}/pg-squeeze:devel-20261222043732-525ae4f@sha256:4d91b628260929d25ef24612ebb8800c1ae2878b6de18ca32da14eefdaab3fe5"
    ),
)
