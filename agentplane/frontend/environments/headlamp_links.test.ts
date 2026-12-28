import { create } from "@bufbuild/protobuf";
import { expect, it } from "vitest";

import { HeadlampSchema } from "../../app/public_config_pb";
import { EnvironmentPodSchema } from "../../controlplane/environments/api/environment_service_pb";
import { changedSandbox, readySandbox, suspendedSandbox } from "../testing/environment";
import { headlampLinks } from "./headlamp_links";

const settings = create(HeadlampSchema, {
  baseUrl: "https://headlamp.test.invalid/ui",
  clusterName: "test cluster",
});
const UID = "00000000-0000-4000-8000-000000000001";

function urls(links: { label: string; url: string }[]): Record<string, string> {
  return Object.fromEntries(links.map((link) => [link.label, link.url]));
}

it("links a Pod Environment's Pod and Node", () => {
  expect(urls(headlampLinks(settings, readySandbox("pod-sandbox", UID)))).toEqual({
    Pod: "https://headlamp.test.invalid/ui/c/test%20cluster/pods/agentplane-test/pod-sandbox",
    Node: "https://headlamp.test.invalid/ui/c/test%20cluster/nodes/test-node",
  });
});

it("links a VM Environment's VirtualMachine, instance, launcher Pod and Node", () => {
  const vm = changedSandbox(readySandbox("vm-sandbox", UID), {
    kubernetesDiagnostics: {
      pod: create(EnvironmentPodSchema, {
        name: "virt-launcher-vm-sandbox-abcde",
        namespace: "agentplane-test",
        uid: "launcher-uid",
        nodeName: "test-node",
        ownerReferences: [
          {
            apiVersion: "kubevirt.io/v1",
            kind: "VirtualMachineInstance",
            name: "vm-sandbox",
            uid: "vmi",
            controller: true,
          },
        ],
      }),
    },
  });
  expect(urls(headlampLinks(settings, vm))).toEqual({
    VirtualMachine:
      "https://headlamp.test.invalid/ui/c/test%20cluster/customresources/virtualmachines.kubevirt.io/agentplane-test/vm-sandbox",
    VirtualMachineInstance:
      "https://headlamp.test.invalid/ui/c/test%20cluster/customresources/virtualmachineinstances.kubevirt.io/agentplane-test/vm-sandbox",
    "launcher Pod":
      "https://headlamp.test.invalid/ui/c/test%20cluster/pods/agentplane-test/virt-launcher-vm-sandbox-abcde",
    Node: "https://headlamp.test.invalid/ui/c/test%20cluster/nodes/test-node",
  });
});

it("links nothing while the Environment has no Pod, and no Node while it is unplaced", () => {
  expect(headlampLinks(settings, suspendedSandbox("suspended-sandbox", UID))).toEqual([]);
  const unplaced = changedSandbox(readySandbox("unplaced-sandbox", UID), {
    kubernetesDiagnostics: {
      pod: create(EnvironmentPodSchema, { name: "unplaced-sandbox", namespace: "agentplane-test" }),
    },
  });
  expect(headlampLinks(settings, unplaced).map((link) => link.label)).toEqual(["Pod"]);
});
