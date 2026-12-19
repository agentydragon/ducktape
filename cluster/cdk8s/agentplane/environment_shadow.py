"""Staging access for the isolated Dispatcher shadow observer."""

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import (
    ContainerResources,
    ContainerSecurityContextProps,
    Cpu,
    CpuResources,
    Deployment,
    DeploymentStrategy,
    MemoryResources,
    PodSecurityContextProps,
    Role,
    RoleBinding,
    RolePolicyRule,
    Secret,
    ServiceAccount,
)
from constructs import Construct
from google.protobuf.duration_pb2 import Duration

from agentplane.session_dispatcher import config_pb2
from cluster.cdk8s import cilium, pod_policy
from cluster.cdk8s.agentplane import database
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_database import SHADOW_ROLE, role_secret_name
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = "environment-shadow"
LABELS = {"app.kubernetes.io/name": NAME}


def access(scope: Construct, env: Environment) -> ServiceAccount:
    shadow = Construct(scope, NAME)
    meta = ApiObjectMetadata(name=NAME, namespace=env.namespace)
    account = ServiceAccount(shadow, "account", metadata=meta, automount_token=True)
    role = Role(
        shadow,
        "role",
        metadata=meta,
        rules=[
            # KubeVirt launcher lookup lists Pods by Sandbox label.
            RolePolicyRule(resources=[custom_resource("", "pods")], verbs=["get", "list"]),
            RolePolicyRule(resources=[custom_resource("", "persistentvolumeclaims")], verbs=["get"]),
            RolePolicyRule(
                resources=[
                    custom_resource("kubevirt.io", kind) for kind in ("virtualmachines", "virtualmachineinstances")
                ],
                verbs=["get"],
            ),
        ],
    )
    RoleBinding(shadow, "binding", metadata=meta, role=role).add_subjects(account)
    NetworkPolicy(
        shadow,
        "network",
        metadata=meta,
        endpoint_selector=LABELS,
        egress=[cilium.dns_egress(), database.egress(env), EgressRule.to_entities(Entity.KUBE_APISERVER)],
    )
    return account


def canary(scope: Construct, env: Environment, account: ServiceAccount, image: str) -> None:
    observer = Construct(scope, "shadow-canary")
    deployment = Deployment(
        observer,
        "deployment",
        metadata=ApiObjectMetadata(name=NAME, namespace=env.namespace, labels=LABELS),
        pod_metadata=ApiObjectMetadata(labels=LABELS),
        replicas=1,
        strategy=DeploymentStrategy.recreate(),
        service_account=account,
        docker_registry_auth=Secret.from_secret_name(observer, "images-creds", image_automation.GITLAB_PULL_SECRET),
        automount_service_account_token=True,
        security_context=PodSecurityContextProps(ensure_non_root=True, user=1000, group=1000),
    )
    credential = SecretRef(namespace=env.namespace, name=role_secret_name(SHADOW_ROLE))
    container = deployment.add_container(
        name=NAME,
        image=image,
        args=["--environment-shadow-only"],
        env_variables={"AGENTPLANE_ENVIRONMENTS_DATABASE_URL": credential.key("uri").env_value(observer, "reader")},
        resources=ContainerResources(
            cpu=CpuResources(request=Cpu.millis(50)),
            memory=MemoryResources(request=Size.mebibytes(128), limit=Size.mebibytes(512)),
        ),
        security_context=ContainerSecurityContextProps(read_only_root_filesystem=True),
    )
    settings = config_pb2.ShadowCanary(
        sandbox_namespace=env.namespace, scan=config_pb2.EnvironmentShadow(interval=Duration(seconds=60), page_size=25)
    )
    SettingsFile(
        observer,
        "settings",
        metadata=ApiObjectMetadata(name=NAME, namespace=env.namespace),
        content=yaml_config(settings),
        path="/etc/environment-shadow/settings.yaml",
    ).mount_into(container, env="AGENTPLANE_SESSIONS_CONFIG_FILE")
    pod_policy.harden(deployment)
