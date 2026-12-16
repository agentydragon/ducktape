"""The change-driven schema migration: this exact console image migrates before the API
serves the new schema.

It shares one Flux Kustomization with the database and the console, which gives it no
ordering guarantee against either -- so it retries instead, until CNPG has bootstrapped
and the Cluster accepts connections. Every attempt leaves its own Pod behind (a Job with
`restartPolicy: Never` creates one per try and does not delete failures), so a genuine
migration bug is still diagnosable from the logs; what it no longer gets is a single
attempt. The Kustomization's `wait` plus this Job's health check keep dependent
Kustomizations from reconciling until it succeeds.

The Job stays image-coupled with the API Deployment through the same image-pins/ entry. A
versioned Job name would instead bind rollout state to repository HEAD and duplicate
alembic_version.
"""

from __future__ import annotations

from cdk8s import ApiObject, ApiObjectMetadata, Duration, JsonPatch, Size
from cdk8s_plus_34 import (
    ContainerResources,
    ContainerSecurityContextProps,
    Cpu,
    CpuResources,
    ImagePullPolicy,
    Job,
    MemoryResources,
    PodSecurityContextProps,
    RestartPolicy,
    Secret,
    ServiceAccount,
)
from constructs import Construct

from cluster.cdk8s import node_scheduling, pod_policy
from cluster.cdk8s.forgejo_registry import image_automation
from cluster.cdk8s.haku import console
from cluster.cdk8s.haku.database import NAMESPACE

NAME = "migration"
_POD_LABEL = "haku-console-migration"


class Migration(Construct):
    """The migration ServiceAccount and Job."""

    def __init__(self, scope: Construct, id: str) -> None:
        super().__init__(scope, id)
        namespace = NAMESPACE
        # No Kubernetes API work: separate from the API ServiceAccount, which can manage
        # narrowly scoped sandbox claims.
        service_account = ServiceAccount(
            self, "serviceaccount", metadata=ApiObjectMetadata(name=NAME, namespace=namespace), automount_token=False
        )
        job = Job(
            self,
            "job",
            metadata=ApiObjectMetadata(
                name=NAME, namespace=namespace, annotations={"kustomize.toolkit.fluxcd.io/force": "enabled"}
            ),
            pod_metadata=ApiObjectMetadata(labels={"app.kubernetes.io/name": _POD_LABEL}),
            select=False,
            # Retries are how this waits for the database, since nothing sequences the two
            # inside one Kustomization. Kubernetes backs off exponentially to a 6m ceiling,
            # so ~10 attempts spans well over the deadline; the deadline is the real bound
            # and covers every attempt, not each one.
            backoff_limit=10,
            active_deadline=Duration.minutes(20),
            restart_policy=RestartPolicy.NEVER,
            service_account=service_account,
            automount_service_account_token=False,
            enable_service_links=False,
            docker_registry_auth=Secret.from_secret_name(
                self, "gitlab-pull-secret-ref", image_automation.GITLAB_PULL_SECRET
            ),
            security_context=PodSecurityContextProps(ensure_non_root=True, user=1000, group=1000),
        )
        job.add_container(
            name="migrate",
            image=f"{console.IMAGE}:{console.PLACEHOLDER_TAG}",
            image_pull_policy=ImagePullPolicy.ALWAYS,
            args=["migrate"],
            # The migration command consumes only the database URL.
            env_variables=console.database_env(self),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(50)),
                memory=MemoryResources(request=Size.mebibytes(128), limit=Size.mebibytes(512)),
            ),
            # Writable: its root filesystem writes are unaudited.
            security_context=ContainerSecurityContextProps(read_only_root_filesystem=False),
        )
        pod_policy.place(job, node_scheduling.HIL_OVH)
        pod_policy.harden(job)
        # cdk8s-plus's Container has no terminationMessagePolicy option.
        ApiObject.of(job).add_json_patch(
            JsonPatch.add("/spec/template/spec/containers/0/terminationMessagePolicy", "FallbackToLogsOnError")
        )
