import type { TraceSearch } from "../../app/public_config_pb";

type TraceTarget = { kind: "environment" | "session"; id: string };

/** Make an Explore link whose TraceQL literal and URL query are independently escaped. */
export function traceSearchUrl(settings: TraceSearch, target: TraceTarget): string {
  // Unscoped: the Environment Runtime sets environment.uid on its resource, other services on their spans.
  const attribute = target.kind === "environment" ? ".environment.uid" : "span.session.id";
  const query = `{ ${attribute} = ${JSON.stringify(target.id)} && resource.deployment.environment.name = ${JSON.stringify(settings.deploymentEnvironment)} }`;
  const base = settings.grafanaBaseUrl.endsWith("/") ? settings.grafanaBaseUrl : `${settings.grafanaBaseUrl}/`;
  const url = new URL("explore", base);
  url.searchParams.set("schemaVersion", "1");
  url.searchParams.set("orgId", "1");
  url.searchParams.set(
    "panes",
    JSON.stringify({
      A: {
        datasource: settings.tempoDatasourceUid,
        queries: [
          {
            refId: "A",
            datasource: { type: "tempo", uid: settings.tempoDatasourceUid },
            queryType: "traceql",
            query,
            limit: 20,
          },
        ],
        range: { from: "now-24h", to: "now" },
      },
    })
  );
  return url.toString();
}
