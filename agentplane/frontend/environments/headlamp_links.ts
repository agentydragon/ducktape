import type { Headlamp } from "../../app/public_config_pb";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { launcherVmi } from "./environment_status";

export type HeadlampLink = { label: string; url: string };

/** Headlamp pages for the Kubernetes objects behind an Environment's current incarnation; absent where none exists. */
export type HeadlampUrls = {
  pod: string;
  node: string | null;
  virtualMachine: string | null;
  virtualMachineInstance: string | null;
};

/**
 * Where Headlamp shows the Environment's Pod (the KubeVirt launcher Pod for a VM), its Node, and for a VM the
 * VirtualMachine and its instance. Null while no Pod exists.
 */
export function headlampUrls(settings: Headlamp, environment: EnvironmentDescriptor): HeadlampUrls | null {
  const pod = environment.kubernetesDiagnostics?.pod;
  if (!pod) return null;
  const cluster = (...path: string[]): string => {
    const base = settings.baseUrl.endsWith("/") ? settings.baseUrl : `${settings.baseUrl}/`;
    return new URL(["c", settings.clusterName, ...path].map(encodeURIComponent).join("/"), base).toString();
  };
  const vmi = launcherVmi(environment);
  return {
    pod: cluster("pods", pod.namespace, pod.name),
    node: pod.nodeName ? cluster("nodes", pod.nodeName) : null,
    // The Environment Controller names the VirtualMachine after the Environment; KubeVirt names its instance the same.
    virtualMachine: vmi
      ? cluster("customresources", "virtualmachines.kubevirt.io", pod.namespace, environment.name)
      : null,
    virtualMachineInstance: vmi
      ? cluster("customresources", "virtualmachineinstances.kubevirt.io", pod.namespace, vmi.name)
      : null,
  };
}

/** The menu's links to those objects. */
export function headlampLinks(settings: Headlamp, environment: EnvironmentDescriptor): HeadlampLink[] {
  const urls = headlampUrls(settings, environment);
  if (!urls) return [];
  const vm = urls.virtualMachine !== null;
  return [
    { label: "VirtualMachine", url: urls.virtualMachine },
    { label: "VirtualMachineInstance", url: urls.virtualMachineInstance },
    { label: vm ? "launcher Pod" : "Pod", url: urls.pod },
    { label: "Node", url: urls.node },
  ].filter((link): link is HeadlampLink => link.url !== null);
}
