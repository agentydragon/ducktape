export const dashboardRoutes = {
  overview: { path: "/", label: "Overview", kind: "overview" },
  aiquota: { path: "/aiquota", label: "AI quota", summaryName: "AI quota", streamLabel: "Quota", kind: "aiquota" },
  spending: {
    path: "/spending",
    label: "Spending",
    summaryName: "spending",
    streamLabel: "Spend",
    kind: "spending",
    tab: "spending",
  },
  transactions: {
    path: "/spending/transactions",
    label: "Transactions",
    kind: "spending",
    tab: "transactions",
  },
  configuration: {
    path: "/spending/configuration",
    label: "Configuration",
    kind: "spending",
    tab: "configuration",
  },
  sustainability: {
    path: "/spending/sustainability",
    label: "Sustainability",
    kind: "spending",
    tab: "sustainability",
  },
  netWorth: { path: "/spending/net-worth", label: "Net Worth", kind: "spending", tab: "net-worth" },
} as const;

export type DashboardRoute = (typeof dashboardRoutes)[keyof typeof dashboardRoutes];
export type SpendTab = Extract<DashboardRoute, { kind: "spending" }>["tab"];

export const spendTabs: { value: SpendTab; label: string; path: string }[] = Object.values(dashboardRoutes)
  .filter((route): route is Extract<DashboardRoute, { kind: "spending" }> => route.kind === "spending")
  .map((route) => ({ value: route.tab, label: route.label, path: route.path }));

const routeByPath = new Map<string, DashboardRoute>(Object.values(dashboardRoutes).map((route) => [route.path, route]));

export function dashboardRouteForPath(pathname: string): DashboardRoute | null {
  if (pathname === "/quotas") return dashboardRoutes.aiquota;
  return routeByPath.get(pathname) ?? null;
}

function legacySpendingRoute(hash: string): { path: string; search: string } | null {
  if (!hash.startsWith("#/")) return null;
  const [legacyPath, ...searchParts] = hash.slice(1).split("?");
  const route = spendTabs.find((candidate) => legacyPath === `/${candidate.value}`);
  if (!route) return null;
  return { path: route.path, search: searchParts.length ? `?${searchParts.join("?")}` : "" };
}

export function canonicalDashboardLocation(pathname: string, search = "", hash = ""): string | null {
  if (pathname === "/spending" && hash.startsWith("#/")) {
    const legacy = legacySpendingRoute(hash);
    if (legacy) return `${legacy.path}${legacy.search || search}`;
  }
  const route = dashboardRouteForPath(pathname);
  if (!route) return null;
  return `${route.path}${search}`;
}

export function canonicalDashboardReturnTarget(target: string, origin: string): string | null {
  try {
    const url = new URL(target, origin);
    if (url.origin !== origin || url.username || url.password) return null;
    return canonicalDashboardLocation(url.pathname, url.search, url.hash);
  } catch {
    return null;
  }
}
