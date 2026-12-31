"""Inline Crossplane ownership of sso-providers using its existing PostgreSQL state."""

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import Role, RoleBinding, RolePolicyRule, ServiceAccount, k8s
from constructs import Construct

from cluster.cdk8s import opentofu
from cluster.cdk8s.api_resource import custom_resource, named_resource
from cluster.cdk8s.manifest_roots import GENERATED_ROOT

NAME = "sso-providers"
WORKSPACE_NAME = "crossplane-sso-providers"
OUTPUT_DIR = f"{GENERATED_ROOT}/authentik/tf/{WORKSPACE_NAME}"
KUBERNETES_IDENTITY = "opentofu-sso-providers"

_IDENTITY_GROUP = "agentplane.m.allegedly.works"
_IDENTITY_RESOURCE = "identities"
_IDENTITY_WRITER = "sso-provider-identity-writer"
_CRD_DISCOVERY = "opentofu-sso-providers-crd-discovery"
STAGING_IDENTITY_NAMESPACE = "agentplane-staging"
STAGING_IDENTITY_NAME = "operator-agentydragon"


def add_identity_access(
    scope: Construct, *, namespace: str, name: str, workspace_namespace: str, workspace_name: str
) -> None:
    role = Role(
        scope,
        "sso-provider-identity-role",
        metadata=ApiObjectMetadata(name=_IDENTITY_WRITER, namespace=namespace),
        rules=[
            # Kubernetes cannot scope CREATE by resource name. The installed admission policy does.
            RolePolicyRule(resources=[custom_resource(_IDENTITY_GROUP, _IDENTITY_RESOURCE)], verbs=["create"]),
            RolePolicyRule(
                resources=[named_resource(_IDENTITY_GROUP, _IDENTITY_RESOURCE, name)], verbs=["get", "patch", "delete"]
            ),
        ],
    )
    workspace = ServiceAccount.from_service_account_name(
        scope, "sso-provider-identity-account", workspace_name, namespace_name=workspace_namespace
    )
    RoleBinding(
        scope,
        "sso-provider-identity-role-binding",
        metadata=ApiObjectMetadata(name=_IDENTITY_WRITER, namespace=namespace),
        role=role,
    ).add_subjects(workspace)


def add_identity_schema_discovery(scope: Construct, *, workspace_namespace: str, workspace_name: str) -> None:
    # kubernetes_manifest lists CRDs to discover schemas before planning the Identity.
    k8s.KubeClusterRole(
        scope,
        "sso-provider-crd-discovery-role",
        metadata=k8s.ObjectMeta(name=_CRD_DISCOVERY),
        rules=[
            k8s.PolicyRule(api_groups=["apiextensions.k8s.io"], resources=["customresourcedefinitions"], verbs=["list"])
        ],
    )
    k8s.KubeClusterRoleBinding(
        scope,
        "sso-provider-crd-discovery-binding",
        metadata=k8s.ObjectMeta(name=_CRD_DISCOVERY),
        role_ref=k8s.RoleRef(api_group="rbac.authorization.k8s.io", kind="ClusterRole", name=_CRD_DISCOVERY),
        subjects=[k8s.Subject(kind="ServiceAccount", name=workspace_name, namespace=workspace_namespace)],
    )


def staging_identity_access_chart(app: App) -> Chart:
    """Render with the chart that creates the staging namespace."""
    result = Chart(app, "sso-staging-identity-access", disable_resource_name_hashes=True)
    add_identity_access(
        result,
        namespace=STAGING_IDENTITY_NAMESPACE,
        name=STAGING_IDENTITY_NAME,
        workspace_namespace=opentofu.NAMESPACE,
        workspace_name=KUBERNETES_IDENTITY,
    )
    return result


def add_identity_admission(scope: Construct, *, namespace: str, name: str, workspace_username: str) -> None:
    # Binding the CR name is not sufficient: the provider uses the external name to find the actual Identity.
    k8s.KubeValidatingAdmissionPolicy(
        scope,
        "sso-provider-identity-admission",
        metadata=k8s.ObjectMeta(name=_IDENTITY_WRITER),
        spec=k8s.ValidatingAdmissionPolicySpec(
            failure_policy="Fail",
            match_constraints=k8s.MatchResources(
                resource_rules=[
                    k8s.NamedRuleWithOperations(
                        api_groups=[_IDENTITY_GROUP],
                        api_versions=["*"],
                        operations=["CREATE", "UPDATE"],
                        resources=[_IDENTITY_RESOURCE],
                    )
                ]
            ),
            match_conditions=[
                k8s.MatchCondition(name="namespace", expression=f"request.namespace == '{namespace}'"),
                k8s.MatchCondition(name="workspace", expression=f"request.userInfo.username == '{workspace_username}'"),
            ],
            validations=[
                k8s.Validation(
                    expression=(
                        f"object.metadata.name == '{name}'"
                        " && (!has(object.metadata.annotations)"
                        " || !('crossplane.io/external-name' in object.metadata.annotations)"
                        f" || object.metadata.annotations['crossplane.io/external-name'] == '{name}')"
                    ),
                    message=f"The SSO Workspace can declare only Identity {name}.",
                )
            ],
        ),
    )
    k8s.KubeValidatingAdmissionPolicyBinding(
        scope,
        "sso-provider-identity-admission-binding",
        metadata=k8s.ObjectMeta(name=_IDENTITY_WRITER),
        spec=k8s.ValidatingAdmissionPolicyBindingSpec(policy_name=_IDENTITY_WRITER, validation_actions=["Deny"]),
    )


def chart(app: App) -> Chart:
    result = opentofu.gitops_workspace_chart(
        app,
        module_name=NAME,
        identity_name=KUBERNETES_IDENTITY,
        secret_accesses=(
            (
                "authentik-secrets",
                "authentik",
                (
                    # keep-sorted start
                    "authentik-auragon-google-email",
                    "authentik-bootstrap",
                    "authentik-google-oauth",
                    "authentik-user-password",
                    # keep-sorted end
                ),
                (
                    # keep-sorted start
                    "agentplane-actions-operator-login",
                    "agentplane-mcp-oauth",
                    "agentplane-oidc",
                    "ai-session-archive-oidc",
                    "airlock-oidc-config",
                    "claude-session-sync-oidc",
                    "cli-proxy-api-admin-oidc",
                    "dashboard-web-oidc-config",
                    "gitlab-oidc",
                    "grafana-oidc-config",
                    "headlamp-oidc-secret",
                    "langfuse-oidc-config",
                    "matrix-oidc-config",
                    "plaid-link-oidc-config",
                    "props-oidc-config",
                    # keep-sorted end
                ),
            ),
            ("attendant-secrets", "attendant", (), ("attendant-oidc",)),
            ("study-casino-secrets", "study-casino", (), ("study-casino-oidc",)),
            ("quest-diagnostics-secrets", "quest-diagnostics", (), ("quest-diagnostics-oidc",)),
        ),
    )
    add_identity_schema_discovery(result, workspace_namespace=opentofu.NAMESPACE, workspace_name=KUBERNETES_IDENTITY)
    add_identity_admission(
        result,
        namespace=STAGING_IDENTITY_NAMESPACE,
        name=STAGING_IDENTITY_NAME,
        workspace_username=f"system:serviceaccount:{opentofu.NAMESPACE}:{KUBERNETES_IDENTITY}",
    )
    return result
