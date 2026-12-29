"""Egress rate limits on OVH nodes, kept just under the bandwidth OVH enforces.

OVH drops what a server sends above its limit, whatever the packet, so a bulk copy costs DNS
and etcd packets too. A queue on our side makes the bulk traffic wait instead.

`nebula1` gets the lower limit: before encryption the flows are still distinguishable, so
fq_codel can let a small one past a bulk one. On `eno1` all Nebula traffic to a peer is one flow;
its limit is the backstop that also covers traffic outside Nebula.
"""

from __future__ import annotations

from dataclasses import dataclass

from cdk8s import App, Chart
from cdk8s_plus_34 import k8s
from python.runfiles import Runfiles

from cluster.cdk8s import namespaces, node_scheduling, pod_policy
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.flux import ConfigMapArgs
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import PRIVILEGED_POD_SECURITY, Vpa

NAME = "egress-shaper"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
_LABELS = {"app.kubernetes.io/name": NAME}
_IMAGE = "docker.io/nicolaka/netshoot:v0.17@sha256:7c6d613e96cbd29bc74f2d1d35035eeb2ec5e7b1cfbbc3277bd697bc3db7b40a"
_SCRIPT = "egress-shaper.sh"
_CONFIG_DIR = "/etc/egress-shaper"


@dataclass(frozen=True, kw_only=True)
class _Limits:
    """Mbit/s, counted with each interface's own packet headers."""

    nebula1: int
    eno1: int


# Only the listed nodes are shaped. ovh-ns104952 is sold with the same 300 Mbit/s as
# ovh-ns104963 but is not held to it.
_LIMITS = {
    # Sold with 500 Mbit/s.
    "ovh-ns102453": _Limits(nebula1=445, eno1=470),
    "ovh-ns103656": _Limits(nebula1=445, eno1=470),
    "ovh-ns103711": _Limits(nebula1=445, eno1=470),
    # Sold with 300 Mbit/s.
    "ovh-ns104963": _Limits(nebula1=270, eno1=285),
}


def config_map() -> ConfigMapArgs:
    """The script, and one limits file per node."""
    return ConfigMapArgs(
        name=f"{NAME}-config",
        namespace=NAME,
        data={
            _SCRIPT: (Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s" / _SCRIPT).read_text(),
            **{node: f"eno1 {limits.eno1}\nnebula1 {limits.nebula1}\n" for node, limits in _LIMITS.items()},
        },
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    # Changing the node's queues needs the host network and NET_ADMIN.
    namespaces.namespace(chart, "namespace", name=NAME, vpa=Vpa.RECOMMEND, labels=PRIVILEGED_POD_SECURITY)
    daemon_set = k8s.KubeDaemonSet(
        chart,
        "daemonset",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=NAME,
            labels=_LABELS,
            annotations={"description": "Caps node egress just under the bandwidth OVH enforces."},
        ),
        spec=k8s.DaemonSetSpec(
            selector=k8s.LabelSelector(match_labels=_LABELS),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=_LABELS),
                spec=k8s.PodSpec(
                    host_network=True,
                    affinity=k8s.Affinity(
                        node_affinity=k8s.NodeAffinity(
                            required_during_scheduling_ignored_during_execution=k8s.NodeSelector(
                                node_selector_terms=[
                                    k8s.NodeSelectorTerm(
                                        match_expressions=[
                                            k8s.NodeSelectorRequirement(
                                                key="kubernetes.io/hostname", operator="In", values=list(_LIMITS)
                                            )
                                        ]
                                    )
                                ]
                            )
                        )
                    ),
                    tolerations=[node_scheduling.CONTROL_PLANE_TOLERATION],
                    automount_service_account_token=False,
                    termination_grace_period_seconds=10,
                    containers=[
                        k8s.Container(
                            name="tc",
                            image=_IMAGE,
                            command=["/bin/sh", f"{_CONFIG_DIR}/{_SCRIPT}", f"{_CONFIG_DIR}/$(NODE_NAME)"],
                            env=[
                                k8s.EnvVar(
                                    name="NODE_NAME",
                                    value_from=k8s.EnvVarSource(
                                        field_ref=k8s.ObjectFieldSelector(field_path="spec.nodeName")
                                    ),
                                )
                            ],
                            readiness_probe=k8s.Probe(
                                exec=k8s.ExecAction(command=["test", "-f", "/tmp/ready"]), period_seconds=10
                            ),
                            security_context=k8s.SecurityContext(
                                run_as_user=0,
                                read_only_root_filesystem=True,
                                capabilities=k8s.Capabilities(drop=["ALL"], add=["NET_ADMIN"]),
                            ),
                            volume_mounts=[
                                k8s.VolumeMount(name="config", mount_path=_CONFIG_DIR, read_only=True),
                                k8s.VolumeMount(name="tmp", mount_path="/tmp"),
                            ],
                            resources=container_resources(cpu="5m", memory="16Mi", memory_limit="64Mi"),
                        )
                    ],
                    volumes=[
                        k8s.Volume(name="config", config_map=k8s.ConfigMapVolumeSource(name=config_map().name)),
                        k8s.Volume(
                            name="tmp", empty_dir=k8s.EmptyDirVolumeSource(size_limit=k8s.Quantity.from_string("1Mi"))
                        ),
                    ],
                ),
            ),
        ),
    )
    pod_policy.harden(daemon_set)
    return chart
