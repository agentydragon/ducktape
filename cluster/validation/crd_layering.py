"""CRD provider prerequisites for Flux dependency validation."""

from __future__ import annotations

# Operator kustomizations and the CRD kinds they manage.
# A kind two providers share is written `Kind.group`.
OPERATOR_CRDS: dict[str, set[str]] = {
    "external-secrets-operator": {
        "ExternalSecret",
        "ClusterExternalSecret",
        "SecretStore",
        "ClusterSecretStore",
        "GithubAccessToken",
        "Password",
        "Fake",
        "VaultDynamicSecret",
    },
    # The HelmRelease in this Kustomization installs ExternalDNS's DNSEndpoint CRD.
    "external-dns": {"DNSEndpoint"},
    "cert-manager": {"Certificate", "CertificateRequest", "Issuer", "ClusterIssuer"},
    "cert-manager-trust": {"Bundle"},
    "crossplane": {"Provider.pkg.crossplane.io", "DeploymentRuntimeConfig.pkg.crossplane.io"},
    "crossplane-provider-buildbuddy": {
        "Secret.buildbuddy.m.allegedly.works",
        "ProviderConfig.buildbuddy.m.allegedly.works",
    },
    "crossplane-provider-homeassistant": {
        "Installation.homeassistant.m.allegedly.works",
        "LongLivedAccessToken.homeassistant.m.allegedly.works",
        "ProviderConfig.homeassistant.m.allegedly.works",
        "User.homeassistant.m.allegedly.works",
    },
    "crossplane-provider-attic": {"Cache.attic.m.allegedly.works", "ProviderConfig.attic.m.allegedly.works"},
    "crossplane-provider-agentplane": {
        "Identity.agentplane.m.allegedly.works",
        "PolicySet.agentplane.m.allegedly.works",
        "PolicyBinding.agentplane.m.allegedly.works",
        "EgressCredential.agentplane.m.allegedly.works",
        "EnvironmentTemplate.agentplane.m.allegedly.works",
        "StoragePool.agentplane.m.allegedly.works",
        "StandingWorkloadRegistration.agentplane.m.allegedly.works",
    },
    "crossplane-provider-litellm": {
        "Key.litellm.m.crossplane.io",
        "Organization.litellm.m.crossplane.io",
        "Team.litellm.m.crossplane.io",
        "ProviderConfig.litellm.m.crossplane.io",
    },
    "crossplane-provider-opentofu": {"Workspace.opentofu.upbound.io", "ProviderConfig.opentofu.upbound.io"},
    "keda": {"ScaledJob", "ScaledObject", "TriggerAuthentication"},
    "kyverno": {"MutatingPolicy", "NamespacedDeletingPolicy", "ValidatingPolicy"},
    "tofu-controller": {"Terraform"},
    # The CRDs, not the HelmRelease: prometheus-operator's only admission webhooks
    # are failurePolicy: Ignore and cover prometheusrules/alertmanagerconfigs, so
    # the prerequisite for any of these kinds is the CRD existing, never Prometheus
    # running. Gating a ServiceMonitor on monitoring-stack withheld a component's
    # scrape config exactly when Prometheus was unhealthy.
    "monitoring-crds": {
        "Alertmanager",
        "AlertmanagerConfig",
        "PodMonitor",
        "Probe",
        "Prometheus",
        "PrometheusAgent",
        "PrometheusRule",
        "ScrapeConfig",
        "ServiceMonitor",
        "ThanosRuler",
    },
    "cnpg": {
        "Cluster",
        "Backup",
        "ScheduledBackup",
        "Pooler",
        "ClusterImageCatalog",
        "ImageCatalog",
        "Database",
        "Publication",
        "Subscription",
        # From the unit's plugin-barman-cloud HelmRelease.
        "ObjectStore",
    },
    "vpa": {"VerticalPodAutoscaler", "VerticalPodAutoscalerCheckpoint"},
    "node-feature-discovery": {"NodeFeatureRule", "NodeFeature", "NodeFeatureGroup"},
    "kubevirt-operator": {"KubeVirt"},
    "kubevirt": {
        "VirtualMachine",
        "VirtualMachineClone",
        "VirtualMachineExport",
        "VirtualMachineInstance",
        "VirtualMachineInstanceMigration",
        "VirtualMachineInstancePreset",
        "VirtualMachineInstanceReplicaSet",
        "VirtualMachinePool",
        "VirtualMachineRestore",
        "VirtualMachineSnapshot",
        "VirtualMachineSnapshotContent",
    },
    "cdi-operator": {"CDI"},
    "cdi": {
        "CDIConfig",
        "DataImportCron",
        "DataSource",
        "DataVolume",
        "ObjectTransfer",
        "StorageProfile",
        "VolumeCloneSource",
        "VolumeImportSource",
        "VolumeSnapshotSource",
        "VolumeUploadSource",
    },
    "agent-sandbox-controller": {"SandboxTemplate", "SandboxWarmPool"},
    "sshpiper-crds": {"Pipe"},
    "seaweedfs-operator": {
        "AdminScript",
        "Bucket",
        "ResourceReferenceGrant",
        "S3Credentials",
        "S3Identity",
        "S3Policy",
        "S3PolicyBinding",
        "Seaweed",
    },
    # From the unit's redis-operator HelmRelease.
    "valkey": {"RedisReplication"},
    "grafana-operator": {"Grafana", "GrafanaDashboard", "GrafanaDatasource", "GrafanaServiceAccount"},
    "clickhouse-operator": {"ClickHouseInstallation", "ClickHouseKeeperInstallation"},
    "volsync": {"ReplicationDestination", "ReplicationSource"},
    "snapshot-controller-crds": {"VolumeSnapshotClass"},
}

# Derived: CRD kind -> operator name (for error messages)
CRD_TO_OPERATOR: dict[str, str] = {kind: operator for operator, kinds in OPERATOR_CRDS.items() for kind in kinds}

# API groups the Kubernetes API server serves without a CRD.
BUILT_IN_API_GROUPS = {
    "",
    "admissionregistration.k8s.io",
    "apiextensions.k8s.io",
    "apiregistration.k8s.io",
    "apps",
    "authentication.k8s.io",
    "authorization.k8s.io",
    "autoscaling",
    "batch",
    "certificates.k8s.io",
    "coordination.k8s.io",
    "discovery.k8s.io",
    "events.k8s.io",
    "flowcontrol.apiserver.k8s.io",
    "internal.apiserver.k8s.io",
    "networking.k8s.io",
    "node.k8s.io",
    "policy",
    "rbac.authorization.k8s.io",
    "resource.k8s.io",
    "scheduling.k8s.io",
    "storage.k8s.io",
    "storagemigration.k8s.io",
}

# API groups whose CRDs exist before any Kustomization in the graph applies. A rendered
# kind outside these groups, BUILT_IN_API_GROUPS and OPERATOR_CRDS fails validation.
BOOTSTRAP_API_GROUPS = {
    # Flux, from `flux bootstrap` (cluster/k8s/flux/flux-system/gotk-components.yaml).
    "helm.toolkit.fluxcd.io",
    "image.toolkit.fluxcd.io",
    "kustomize.toolkit.fluxcd.io",
    "notification.toolkit.fluxcd.io",
    "source.extensions.fluxcd.io",
    "source.toolkit.fluxcd.io",
    # Cilium, which registers its own CRDs, and the Gateway API CRDs it requires: both
    # from cluster/terraform/main/cilium.tf.
    "cilium.io",
    "gateway.networking.k8s.io",
}
