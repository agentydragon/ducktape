"""agent-rbac-base: the claude-sandbox namespace (its quota, limits, admin Role, bindings and
janitor) and the shared agent-facing ClusterRoles other directories bind. Permissions and
bindings: cluster/docs/agent_rbac.md.

Every Role is a tier-2 `k8s.KubeRole`/`k8s.KubeClusterRole`: rules keep the exact grouping they
are reviewed in.
"""

from __future__ import annotations

from cdk8s import App, Chart
from cdk8s_plus_34 import k8s
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecHealthChecks

from cluster.cdk8s import agent_access_profiles as access, namespaces
from cluster.cdk8s.container_resources import quantities, sandbox_limits
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on
from cluster.cdk8s.kyverno.janitor import ApiResource, janitor
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import Vpa

NAME = "agent-rbac-base"
NAMESPACE = "claude-sandbox"
OUTPUT_DIR = f"{GENERATED_ROOT}/agents/agent-rbac-base"

_RBAC_GROUP = "rbac.authorization.k8s.io"
_ADMIN_ROLE = "admin"
_READ = ["get", "list", "watch"]
_SANDBOX_USERS = "oidc-ksbx-groups:kubectl-sandbox-users"


def _read(api_group: str, *resources: str) -> k8s.PolicyRule:
    return k8s.PolicyRule(api_groups=[api_group], resources=list(resources), verbs=_READ)


def _cluster_role(chart: Chart, name: str, *rules: k8s.PolicyRule) -> None:
    k8s.KubeClusterRole(chart, name, metadata=k8s.ObjectMeta(name=name), rules=list(rules))


# Ad-hoc compute is parked: external-session identities and credentials stay, Pods do not.
# TODO: Give claude-sandbox an egress proxy before admitting Pods again. Its agents-mitmproxy (and
#   the Kyverno policy injecting it) was deleted while parked, leaving the deny-all
#   `parked-compute-egress` as the namespace's only egress policy. Add a proxy, its injection
#   policy and fence, then drop the raise in `_add_sandbox`.
_PODS = 0


def _add_sandbox(chart: Chart) -> None:
    if _PODS:
        raise NotImplementedError("claude-sandbox has no egress proxy: add one before admitting Pods")
    namespaces.namespace(
        chart, "namespace", name=NAMESPACE, vpa=Vpa.RECOMMEND, labels={"name": NAMESPACE, "environment": "development"}
    )
    k8s.KubeResourceQuota(
        chart,
        "quota",
        metadata=k8s.ObjectMeta(name="quota", namespace=NAMESPACE),
        spec=k8s.ResourceQuotaSpec(
            hard=quantities(
                {
                    "requests.cpu": "8",
                    "requests.memory": "16Gi",
                    "limits.cpu": "8",
                    "limits.memory": "16Gi",
                    "pods": str(_PODS),
                    "services": "30",
                    "configmaps": "30",
                    "persistentvolumeclaims": "30",
                    "requests.storage": "50Gi",
                }
            )
        ),
    )
    # The namespace survives for external-session credentials and identities, not compute.
    # Keep a fail-closed fence after retiring the proxy-owned clusterwide allow policy.
    k8s.KubeNetworkPolicy(
        chart,
        "parked-compute-egress",
        metadata=k8s.ObjectMeta(name="parked-compute-egress", namespace=NAMESPACE),
        spec=k8s.NetworkPolicySpec(pod_selector=k8s.LabelSelector(), policy_types=["Egress"], egress=[]),
    )
    k8s.KubeLimitRange(
        chart,
        "limits",
        metadata=k8s.ObjectMeta(name="limits", namespace=NAMESPACE),
        spec=sandbox_limits(max_pod_cpu="8", max_pod_memory="16Gi"),
    )
    k8s.KubeRole(
        chart,
        "admin-role",
        metadata=k8s.ObjectMeta(name=_ADMIN_ROLE, namespace=NAMESPACE),
        rules=[
            # Full access within claude-sandbox namespace (including secrets)
            k8s.PolicyRule(
                api_groups=[""],
                resources=[
                    # keep-sorted start
                    "configmaps",
                    "events",
                    "persistentvolumeclaims",
                    "pods",
                    "pods/attach",
                    "pods/exec",
                    "pods/log",
                    "secrets",
                    "services",
                    # keep-sorted end
                ],
                verbs=["*"],
            ),
            k8s.PolicyRule(
                api_groups=["apps"], resources=["deployments", "statefulsets", "daemonsets", "replicasets"], verbs=["*"]
            ),
            k8s.PolicyRule(api_groups=["batch"], resources=["jobs", "cronjobs"], verbs=["*"]),
            k8s.PolicyRule(
                api_groups=["postgresql.cnpg.io"], resources=["clusters", "publications", "subscriptions"], verbs=["*"]
            ),
        ],
    )
    k8s.KubeRoleBinding(
        chart,
        "admin-binding",
        metadata=k8s.ObjectMeta(name=_ADMIN_ROLE, namespace=NAMESPACE),
        role_ref=k8s.RoleRef(api_group=_RBAC_GROUP, kind="Role", name=_ADMIN_ROLE),
        subjects=[k8s.Subject(kind="Group", name=_SANDBOX_USERS, api_group=_RBAC_GROUP)],
    )
    # The sandbox is ephemeral by contract: agents get full CRUD and a shared quota, and nothing
    # here is GitOps-managed, so forgotten experiments otherwise linger and pin the quota forever.
    # CronJob is included deliberately -- an orphaned CronJob is self-renewing litter that keeps
    # spawning fresh Jobs. Owned children (ReplicaSets, Job pods) go via cascade when their parent
    # is reaped. Delete RBAC comes from the two aggregated ClusterRoles in kyverno/policies/
    # (cleanup-controller-{jobs,workloads}).
    janitor(
        chart,
        "janitor",
        name="sandbox-janitor",
        namespace=NAMESPACE,
        schedule="20 * * * *",
        resources=[
            ApiResource(group="", version="v1", resource="pods"),
            ApiResource(group="apps", version="v1", resource="deployments"),
            ApiResource(group="apps", version="v1", resource="statefulsets"),
            ApiResource(group="batch", version="v1", resource="jobs"),
            ApiResource(group="batch", version="v1", resource="cronjobs"),
            ApiResource(group="", version="v1", resource="services"),
        ],
    )


def _add_cluster_roles(chart: Chart) -> None:
    core_api_resources = (
        "nodes",
        "namespaces",
        "pods",
        "pods/status",
        "serviceaccounts",
        "services",
        "endpoints",
        "persistentvolumeclaims",
        "persistentvolumes",
        "resourcequotas",
        "limitranges",
        "events",
    )
    monitoring_resources = ("prometheuses", "alertmanagers", "servicemonitors", "podmonitors", "prometheusrules")
    # LINSTOR mirrors its controller database into cluster-scoped CRDs under a single internal
    # API group. Without them a reader sees a Bound volume and a kubelet that cannot stat
    # /dev/drbdN on the target node, but not what LINSTOR itself believes about the volume. The
    # mirror answers placement: which node holds the resource, which storage pool backs it, the
    # layer stack in use, the expected minor number, and the per-node satellite capacity and fail
    # flag. That settles "registered on a different node" against "pool not registered here".
    #
    # It is the controller database, not the satellite answer. Measured on the live cluster,
    # ``layerdrbdresources`` carries only ``al_stripes``, ``al_stripe_size``, ``flags``,
    # ``layer_resource_id``, ``node_id`` and ``peer_slots``, and ``layerdrbdvolumes`` only
    # ``layer_resource_id`` and ``vlm_nr``; no kind in the group exposes a device path,
    # connection state or disk state. A volume the database lists but the host cannot stat is
    # therefore only half diagnosed here, and the other half is in the satellite and CSI node
    # logs, which the log classification in ``namespace_access`` opens.
    #
    # ``layer_resource_id`` is the only cross-reference between the layer kinds and the
    # registrations. The table that owns it, ``layerresourceids``, also names the layer kind, the
    # parent layer, the layer suffix, the node and the suspended flag, so without it the layer
    # records cannot be tied back to a PVC.
    #
    # Excluded on purpose: ``layerdrbdresourcedefinitions`` carries the DRBD shared secret as an
    # inline plaintext value on every resource definition instead of as a Secret reference, so
    # reading it is a credential read. Nothing needed is lost: the layer stack comes from
    # ``resourcedefinitions.layer_stack`` and the minor number from
    # ``layerdrbdvolumedefinitions``. authtokens, s3remotes, ebsremotes and linstorremotes mirror
    # credentials; keyvaluestore and propscontainers hold arbitrary controller properties;
    # layerluksvolumes carries a Secret reference. Resource names that repeat core names (nodes,
    # resources, volumes) match per API group, so no core object becomes readable here.
    linstor_diagnostics_resources = (
        "layerdrbdresources",
        "layerdrbdvolumedefinitions",
        "layerdrbdvolumes",
        "layerresourceids",
        "layerstoragevolumes",
        "nodeconnections",
        "nodestorpool",
        "nodes",
        "resourceconnections",
        "resourcedefinitions",
        "resources",
        "satellitescapacity",
        "storpooldefinitions",
        "volumeconnections",
        "volumedefinitions",
        "volumes",
        "volumegroups",
    )
    # CiliumEndpoint includes free-form status logs and controller failure messages.
    cilium_resources = (
        "ciliumnetworkpolicies",
        "ciliumclusterwidenetworkpolicies",
        "ciliumcidrgroups",
        "ciliuml2announcementpolicies",
        "ciliumloadbalancerippools",
        "ciliumnodes",
    )
    gateway_resources = (
        "gateways",
        "httproutes",
        "tlsroutes",
        "grpcroutes",
        "backendtlspolicies",
        "gatewayclasses",
        "listenersets",
        "referencegrants",
        "tcproutes",
        "udproutes",
    )
    admission_resources = (
        "mutatingwebhookconfigurations",
        "validatingwebhookconfigurations",
        "mutatingadmissionpolicies",
        "mutatingadmissionpolicybindings",
        "validatingadmissionpolicies",
        "validatingadmissionpolicybindings",
    )
    agentplane_resources = (
        "egresscredentials",
        "identities",
        "policybindings",
        "policysets",
        "standingworkloadregistrations",
        "storagepools",
    )
    # GrafanaServiceAccount reports the token Secret's name and namespace. Grafana,
    # GrafanaDatasource and GrafanaContactPoint can carry inline passwords or tokens in
    # config, secureJsonData or receiver settings. GrafanaManifest can embed those objects.
    grafana_resources = (
        "grafanaalertrulegroups",
        "grafanadashboards",
        "grafanafolders",
        "grafanalibrarypanels",
        "grafanamutetimings",
        "grafananotificationpolicies",
        "grafananotificationpolicyroutes",
        "grafananotificationtemplates",
        "grafanaserviceaccounts",
    )
    # S3Credentials.status.accessKey is an identifier. Signing requires the secret key
    # in the Secret named by spec.secretRef. BucketNotification webhook URLs and
    # AdminScript bodies can embed credentials. Also omit Seaweed and
    # SeaweedCSIDriver: server environment variables and storage class parameters accept
    # arbitrary values.
    seaweed_resources = (
        "bucketlifecyclepolicies",
        "buckets",
        "resourcereferencegrants",
        "s3credentials",
        "s3identities",
        "s3oidcproviders",
        "s3policies",
        "s3policybindings",
        "s3roles",
        "seaweedbackups",
        "seaweedrestores",
    )
    # RBAC returns the entire object, including status. Keep these out of cluster-wide reads
    # even when the current deployment uses Secret references:
    # - VirtualMachine, VirtualMachineInstance and VirtualMachinePool can include cloud-init
    #   user data. Only the named CPAP and BuildBuddy exceptions in agent_access_profiles
    #   have dedicated reader Roles. DataVolume accepts literal HTTP extraHeaders.
    # - KEDA ScaledObject triggers can contain connection strings. Only the named BuildBuddy scaler
    #   is reviewed. Barman ObjectStore allows literal sidecar environment variables.
    # - SecretStore and ClusterSecretStore allow literal webhook and Vault headers.
    #   ClusterExternalSecret can embed values in the target Secret template.
    # - VolSync ReplicationSource and ReplicationDestination expose mover logs in
    #   status.latestMoverStatus.logs, bypassing namespace restrictions on Pod logs.
    #
    # Also omit resources with open-ended configuration that could embed credentials:
    # ClickHouseInstallation and ClickHouseKeeperInstallation (config files and Pod
    # templates), CiliumEnvoyConfig (inline Envoy resources), CDI (component patches)
    # and Piraeus LinstorCluster, LinstorSatelliteConfiguration and LinstorSatellite
    # (patches and properties independent of the TLS and passphrase Secret references).
    diagnostics_read_grants: tuple[tuple[str, tuple[str, ...]], ...] = (
        # keep-sorted start
        ("", core_api_resources),
        ("acme.cert-manager.io", ("orders",)),
        ("admissionregistration.k8s.io", admission_resources),
        ("agentplane.m.allegedly.works", agentplane_resources),
        ("apiextensions.crossplane.io", ("*",)),
        ("apiextensions.k8s.io", ("customresourcedefinitions",)),
        ("apiregistration.k8s.io", ("apiservices",)),
        ("apps", ("deployments", "replicasets", "statefulsets", "daemonsets")),
        ("attic.m.allegedly.works", ("providerconfigs",)),
        ("autoscaling", ("horizontalpodautoscalers",)),
        ("autoscaling.k8s.io", ("verticalpodautoscalers", "verticalpodautoscalercheckpoints")),
        ("batch", ("jobs", "cronjobs")),
        ("buildbuddy.m.allegedly.works", ("providerconfigs",)),
        ("cert-manager.io", ("certificates", "certificaterequests", "issuers", "clusterissuers")),
        ("cilium.io", cilium_resources),
        ("coordination.k8s.io", ("leases",)),
        ("discovery.k8s.io", ("endpointslices",)),
        ("dns.cav.enablers.ob", ("clusterzones", "clusterrrsets")),
        ("external-secrets.io", ("externalsecrets",)),
        ("externaldns.k8s.io", ("dnsendpoints",)),
        ("flowcontrol.apiserver.k8s.io", ("flowschemas", "prioritylevelconfigurations")),
        ("gateway.networking.k8s.io", gateway_resources),
        ("grafana.integreatly.org", grafana_resources),
        ("helm.toolkit.fluxcd.io", ("helmreleases",)),
        ("image.toolkit.fluxcd.io", ("imagepolicies", "imagerepositories", "imageupdateautomations")),
        ("infra.contrib.fluxcd.io", ("terraforms",)),
        ("internal.linstor.linbit.com", linstor_diagnostics_resources),
        # TODO: Consider restoring a narrowly scoped way for agents to request Flux
        # reconciliation, without granting arbitrary Kustomization patches.
        ("kustomize.toolkit.fluxcd.io", ("kustomizations",)),
        ("kyverno.io", ("clusterpolicies", "policies")),
        ("litellm.crossplane.io", ("keys", "teams")),
        ("litellm.m.crossplane.io", ("*",)),
        ("metrics.k8s.io", ("pods", "nodes")),
        ("migrations.kubevirt.io", ("migrationpolicies",)),
        # No nodes/proxy, even get-only: the kubelet authorizes a WebSocket /exec handshake as
        # `get` on nodes/proxy, so the grant is command execution in any pod on the node.
        # Kubelet stats and metrics are scraped by Prometheus.
        ("monitoring.coreos.com", monitoring_resources),
        ("networking.k8s.io", ("ingresses", "ingressclasses", "networkpolicies", "ipaddresses", "servicecidrs")),
        ("nfd.k8s-sigs.io", ("nodefeatures",)),
        ("node.k8s.io", ("runtimeclasses",)),
        ("notification.toolkit.fluxcd.io", ("receivers", "alerts", "providers")),
        ("opentofu.m.upbound.io", ("*",)),
        ("opentofu.upbound.io", ("*",)),
        ("ops.crossplane.io", ("*",)),
        ("pkg.crossplane.io", ("*",)),
        ("policies.kyverno.io", ("mutatingpolicies", "namespaceddeletingpolicies", "validatingpolicies")),
        ("policy", ("poddisruptionbudgets",)),
        ("postgresql.cnpg.io", ("clusters", "backups", "scheduledbackups", "databases")),
        ("protection.crossplane.io", ("*",)),
        ("redis.redis.opstreelabs.in", ("redisreplications",)),
        ("resource.k8s.io", ("resourceslices",)),
        ("scheduling.k8s.io", ("priorityclasses",)),
        ("seaweed.seaweedfs.com", seaweed_resources),
        ("snapshot.storage.k8s.io", ("volumesnapshots",)),
        ("source.extensions.fluxcd.io", ("artifactgenerators",)),
        ("source.toolkit.fluxcd.io", ("gitrepositories", "helmrepositories", "ocirepositories", "helmcharts")),
        ("storage.k8s.io", ("storageclasses", "volumeattachments", "csidrivers", "csinodes", "csistoragecapacities")),
        ("trust.cert-manager.io", ("bundles",)),
        ("wgpolicyk8s.io", ("policyreports", "clusterpolicyreports")),
        (_RBAC_GROUP, ("roles", "rolebindings", "clusterroles", "clusterrolebindings")),
        # keep-sorted end
    )
    # All objects in these groups are readable, including arbitrary EnvironmentConfig data and
    # OpenTofu Workspace outputs. Keep secret values out of inline fields; this role grants no
    # core Secret access or direct access to an OpenTofu state backend.
    diagnostics_rules: list[k8s.PolicyRule] = []
    for api_group, resources in diagnostics_read_grants:
        diagnostics_rules.append(_read(api_group, *resources))
    # The source reference on a Kustomization supplies the artifact name.
    diagnostics_rules.append(
        k8s.PolicyRule(api_groups=["source.toolkit.fluxcd.io"], resources=["externalartifacts"], verbs=["get"])
    )
    # SubjectAccessReview / LocalSubjectAccessReview answer "could <subject> do <action>?"
    # directly from the apiserver's authorizer -- the authoritative complement to reading the
    # Role/binding graph above (e.g. "why is this ServiceAccount's pods/exec denied?"). This
    # "create" grants nothing: a review persists no object and changes no state -- it is a
    # read-only authorization probe. It reveals only what the RBAC objects readable above
    # already imply, so it stays secret-free and adds no ability to act.
    diagnostics_rules.append(
        k8s.PolicyRule(
            api_groups=["authorization.k8s.io"],
            resources=["subjectaccessreviews", "localsubjectaccessreviews"],
            verbs=["create"],
        )
    )
    # pods/log and configmaps are granted via namespaced RoleBindings to logs-configmaps-reader
    # in monitoring, kube-system, flux-system, grocy-sf, grocy-vallejo, airlock, authentik.
    _cluster_role(chart, access.CLUSTER_READER.name, *diagnostics_rules)
    # Pod logs explicitly classified as safe for durable agent access. Additive to
    # agent-readable-namespace-metadata; grants only the Kubernetes log subresource. A Namespace
    # classified LOGS in namespace_access receives both Flux-owned bindings.
    _cluster_role(
        chart, "agent-readable-namespace-logs", k8s.PolicyRule(api_groups=[""], resources=["pods/log"], verbs=["get"])
    )
    # Read-only namespace state explicitly classified as safe for durable agent access.
    #
    # Deliberately excludes Secrets, External Secrets/SecretStores, pod logs, and every write or
    # exec-like subresource. ConfigMaps and controller CRs are included only when the GitOps-owned
    # Namespace opts in, asserting that its non-secret configuration and workload metadata are not
    # sensitive.
    _cluster_role(
        chart,
        "agent-readable-namespace-metadata",
        _read("", "pods", "services", "configmaps", "persistentvolumeclaims", "events"),
        _read("apps", "deployments", "replicasets", "statefulsets", "daemonsets"),
        _read("batch", "jobs", "cronjobs"),
        _read("autoscaling", "horizontalpodautoscalers"),
        _read("autoscaling.k8s.io", "verticalpodautoscalers"),
        _read("policy", "poddisruptionbudgets"),
        # Flux image promotion state. These objects expose image names, tags, revisions, and
        # policy status, but not registry credentials or Secret data.
        _read("image.toolkit.fluxcd.io", "imagerepositories", "imagepolicies", "imageupdateautomations"),
        _read("networking.k8s.io", "ingresses", "networkpolicies"),
        _read("gateway.networking.k8s.io", "gateways", "httproutes", "tlsroutes", "grpcroutes"),
    )
    _cluster_role(chart, "logs-configmaps-reader", _read("", "pods/log", "configmaps"))
    _cluster_role(
        chart,
        "namespace-diagnostics-reader",
        _read("", "pods", "pods/log", "services", "configmaps", "persistentvolumeclaims", "events"),
        _read("apps", "deployments", "replicasets", "statefulsets"),
        _read("batch", "jobs", "cronjobs"),
    )
    _cluster_role(chart, "secrets-reader", _read("", "secrets"))
    # The `public-inventory` grants (agent_access_profiles.PUBLIC_INVENTORY): narrow cluster-scoped
    # inventory for presets that must not hold cluster-diagnostics-reader, which also exposes all
    # Pods, PVs, RBAC and webhooks. Node inventory excludes nodes/proxy, node logs and metrics.
    # TODO: drop the retired workload's `public-coder-agent-` prefix in a staged rename.
    _cluster_role(chart, access.NODE_READER.name, _read("", "nodes"))
    _cluster_role(
        chart,
        access.CLUSTER_METADATA_READER.name,
        _read("apiextensions.k8s.io", "customresourcedefinitions"),
        k8s.PolicyRule(api_groups=["metrics.k8s.io"], resources=["nodes"], verbs=["get", "list"]),
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    _add_sandbox(chart)
    _add_cluster_roles(chart)
    return chart


def claude_rbac(
    flux_chart: Chart,
    directory: RenderedDirectory,
    kyverno_policies: Kustomization,
    *,
    health_checks: list[KustomizationSpecHealthChecks],
) -> Kustomization:
    # TODO: migrate this live Flux object name to agent-rbac-base in a staged
    # change. Renaming it directly would delete the old Kustomization and may prune
    # its inventory before the replacement owns the same RBAC resources.
    name = "claude-rbac"
    return flux_kustomization(
        flux_chart,
        name,
        directory,
        retry_interval=None,
        wait=None,
        timeout="2m",
        depends_on=[flux_kustomization_depends_on(kyverno_policies)],
        health_checks=health_checks,
        description=(
            "Lightweight base for agent RBAC. Claude sandbox namespace + shared "
            "ClusterRoles. Must not depend on service or database kustomizations."
        ),
    )
