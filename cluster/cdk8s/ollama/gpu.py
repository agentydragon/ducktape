"""Local Wyrm2 GPU checkpoint storage and the callers allowed to reach inference servers."""

from cdk8s_plus_34 import k8s
from constructs import Construct

from cluster.cdk8s import cilium
from cluster.cdk8s.monitoring import alloy_endpoints
from cluster.cdk8s.ollama.backend import NAMESPACE
from cluster.cdk8s.service_ref import Pods, ServiceRef

NODE = "wyrm2"
MODELS_ROOT = "/games/llm-models"
HOSTNAME_LABEL = "kubernetes.io/hostname"


def local_claim(scope: Construct, path: str, claim: str, capacity: str, namespace: str = NAMESPACE) -> None:
    size = k8s.Quantity.from_string(capacity)
    volume = f"{NODE}-{claim}"
    k8s.KubePersistentVolume(
        scope,
        f"{claim}-pv",
        metadata=k8s.ObjectMeta(name=volume),
        spec=k8s.PersistentVolumeSpec(
            access_modes=["ReadWriteOnce"],
            capacity={"storage": size},
            claim_ref=k8s.ObjectReference(name=claim, namespace=namespace),
            local=k8s.LocalVolumeSource(path=path),
            node_affinity=k8s.VolumeNodeAffinity(
                required=k8s.NodeSelector(
                    node_selector_terms=[
                        k8s.NodeSelectorTerm(
                            match_expressions=[
                                k8s.NodeSelectorRequirement(key=HOSTNAME_LABEL, operator="In", values=[NODE])
                            ]
                        )
                    ]
                )
            ),
            persistent_volume_reclaim_policy="Retain",
            storage_class_name="",
        ),
    )
    k8s.KubePersistentVolumeClaim(
        scope,
        f"{claim}-pvc",
        metadata=k8s.ObjectMeta(name=claim, namespace=namespace),
        spec=k8s.PersistentVolumeClaimSpec(
            access_modes=["ReadWriteOnce"],
            storage_class_name="",
            volume_name=volume,
            resources=k8s.VolumeResourceRequirements(requests={"storage": size}),
        ),
    )


def ingress(scope: Construct, service: ServiceRef) -> k8s.KubeNetworkPolicy:
    # LiteLLM authenticates clients; Gatus probes health and Alloy scrapes metrics.
    return k8s.KubeNetworkPolicy(
        scope,
        f"{service.name}-ingress",
        metadata=k8s.ObjectMeta(name=f"{service.name}-ingress", namespace=NAMESPACE),
        spec=k8s.NetworkPolicySpec(
            pod_selector=k8s.LabelSelector(match_labels=service.pods.selector),
            policy_types=["Ingress"],
            ingress=[
                k8s.NetworkPolicyIngressRule(
                    from_=[
                        k8s.NetworkPolicyPeer(
                            namespace_selector=k8s.LabelSelector(
                                match_labels={"kubernetes.io/metadata.name": peer.namespace}
                            ),
                            pod_selector=k8s.LabelSelector(match_labels=peer.selector),
                        )
                        for peer in (
                            Pods.for_app(namespace="litellm", name="litellm"),
                            cilium.PROBER,
                            # The GPU node, wyrm2, runs NixOS.
                            alloy_endpoints.NIXOS,
                        )
                    ],
                    ports=[k8s.NetworkPolicyPort(port=k8s.IntOrString.from_number(service.pod_port), protocol="TCP")],
                )
            ],
        ),
    )
