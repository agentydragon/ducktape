import type { HeadlampSettings } from "../../app_service_pb";
import type { EnvironmentDescriptor } from "../../../environments/v1/environment_service_pb";
import { launcherVmi } from "./sandbox_status";

export type HeadlampLink = { label: string; url: string };

/** Headlamp pages for the Kubernetes objects behind a Sandbox's current incarnation; absent where none exists. */
export type HeadlampUrls = {
  pod: string;
  node: string | null;
  virtualMachine: string | null;
  virtualMachineInstance: string | null;
};

/**
 * Where Headlamp shows the Sandbox's Pod (the KubeVirt launcher Pod for a VM), its Node, and for a VM the
 * VirtualMachine and its instance. Null while no Pod exists.
 */
export function headlampUrls(settings: HeadlampSettings, sandbox: EnvironmentDescriptor): HeadlampUrls | null {
  const pod = sandbox.kubernetesDiagnostics?.pod;
  if (!pod) return null;
  const cluster = (...path: string[]): string => {
    const base = settings.baseUrl.endsWith("/") ? settings.baseUrl : `${settings.baseUrl}/`;
    return new URL(["c", settings.clusterName, ...path].map(encodeURIComponent).join("/"), base).toString();
  };
  const vmi = launcherVmi(sandbox);
  return {
    pod: cluster("pods", pod.namespace, pod.name),
    node: pod.nodeName ? cluster("nodes", pod.nodeName) : null,
    // The Sandbox Controller names the VirtualMachine after the Sandbox; KubeVirt names its instance the same.
    virtualMachine: vmi ? cluster("customresources", "virtualmachines.kubevirt.io", pod.namespace, sandbox.name) : null,
    virtualMachineInstance: vmi
      ? cluster("customresources", "virtualmachineinstances.kubevirt.io", pod.namespace, vmi.name)
      : null,
  };
}

/** The menu's links to those objects. */
export function headlampLinks(settings: HeadlampSettings, sandbox: EnvironmentDescriptor): HeadlampLink[] {
  const urls = headlampUrls(settings, sandbox);
  if (!urls) return [];
  const vm = urls.virtualMachine !== null;
  return [
    { label: "VirtualMachine", url: urls.virtualMachine },
    { label: "VirtualMachineInstance", url: urls.virtualMachineInstance },
    { label: vm ? "launcher Pod" : "Pod", url: urls.pod },
    { label: "Node", url: urls.node },
  ].filter((link): link is HeadlampLink => link.url !== null);
}
