import type { HeadlampSettings } from "../../app_service_pb";
import type { EnvironmentDescriptor } from "../../../environments/v1/environment_service_pb";
import { launcherVmi } from "./sandbox_status";

export type HeadlampLink = { label: string; url: string };

/**
 * Headlamp pages for the Kubernetes objects behind the Sandbox's current incarnation: its Pod (the
 * KubeVirt launcher Pod for a VM), the Node, and for a VM the VirtualMachine and its instance.
 * Nothing is linked while no Pod exists.
 */
export function headlampLinks(settings: HeadlampSettings, sandbox: EnvironmentDescriptor): HeadlampLink[] {
  const pod = sandbox.kubernetesDiagnostics?.pod;
  if (!pod) return [];
  const cluster = (...path: string[]): string => {
    const base = settings.baseUrl.endsWith("/") ? settings.baseUrl : `${settings.baseUrl}/`;
    return new URL(["c", settings.clusterName, ...path].map(encodeURIComponent).join("/"), base).toString();
  };
  const links: HeadlampLink[] = [];
  const vmi = launcherVmi(sandbox);
  if (vmi) {
    // The Sandbox Controller names the VirtualMachine after the Sandbox; KubeVirt names its instance the same.
    links.push({
      label: "VirtualMachine",
      url: cluster("customresources", "virtualmachines.kubevirt.io", pod.namespace, sandbox.name),
    });
    links.push({
      label: "VirtualMachineInstance",
      url: cluster("customresources", "virtualmachineinstances.kubevirt.io", pod.namespace, vmi.name),
    });
  }
  links.push({ label: vmi ? "launcher Pod" : "Pod", url: cluster("pods", pod.namespace, pod.name) });
  if (pod.nodeName) links.push({ label: "Node", url: cluster("nodes", pod.nodeName) });
  return links;
}
