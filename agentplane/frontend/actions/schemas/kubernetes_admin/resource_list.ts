import type * as z from "zod";
import type { resourcesListArguments } from "./arguments";

type ListArgs = z.infer<typeof resourcesListArguments>;

// Only make scope claims for recognized group/version/kind combinations.
// Other APIs (including CRDs) may reuse these Kind names at either scope.
const namespaced = new Set([
  "v1/Pod",
  "v1/Secret",
  "v1/ConfigMap",
  "v1/Service",
  "v1/ServiceAccount",
  "v1/PersistentVolumeClaim",
  "apps/v1/Deployment",
  "apps/v1/StatefulSet",
  "apps/v1/DaemonSet",
  "apps/v1/ReplicaSet",
  "batch/v1/Job",
  "batch/v1/CronJob",
  "networking.k8s.io/v1/Ingress",
]);
const clusterScoped = new Set([
  "v1/Node",
  "v1/Namespace",
  "v1/PersistentVolume",
  "apiextensions.k8s.io/v1/CustomResourceDefinition",
]);

export function resourceListTitle({ apiVersion, kind, namespace }: ListArgs): string {
  const key = `${apiVersion}/${kind}`;
  const target = `List ${kind} · ${apiVersion}`;
  if (clusterScoped.has(key)) return `${target} · cluster-wide${namespace ? ` (namespace ${namespace} ignored)` : ""}`;
  if (namespaced.has(key)) return `${target} · ${namespace ? `in namespace ${namespace}` : "across all namespaces"}`;
  return `${target} · ${namespace ? `requested namespace: ${namespace}` : "no namespace specified"}`;
}

export function resourceListOptions(args: ListArgs): string[] {
  const options: string[] = [];
  if (args.labelSelector) options.push(`Label: ${args.labelSelector}`);
  if (args.fieldSelector) options.push(`Field: ${args.fieldSelector}`);
  if (!options.length) options.push("No selectors");
  options.push(args.limit ? `Up to ${args.limit} per page` : "No page limit");
  if (args.continue) options.push("Continued page");
  return options;
}
