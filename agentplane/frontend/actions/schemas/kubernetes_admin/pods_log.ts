import { kubernetesTarget } from "./target";

/** The operation and decision-relevant source in both compact surfaces. Tail limits belong in the details. */
export function podsLogSource(args: {
  name: string;
  namespace?: string | undefined;
  container?: string | undefined;
  previous?: boolean | undefined;
}): { target: string; suffix: string } {
  const { name, namespace, container, previous } = args;
  return {
    target: kubernetesTarget("Pod", name, namespace),
    suffix: (container === undefined ? "" : `, container ${container}`) + (previous === true ? ", previous run" : ""),
  };
}

export function podsLogLimit(tail: number | undefined): string | undefined {
  if (tail === undefined) return undefined;
  // In kubernetes-mcp-server v0.0.66, nonpositive tail values use the provider default.
  return tail > 0 ? `last ${tail} ${tail === 1 ? "line" : "lines"}` : "last 100 lines (default)";
}
