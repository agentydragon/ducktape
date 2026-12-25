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
  return routeByPath.get(pathname) ?? null;
}

export function canonicalDashboardReturnTarget(target: string, origin: string): string | null {
  try {
    const url = new URL(target, origin);
    if (url.origin !== origin || url.username || url.password) return null;
    const route = dashboardRouteForPath(url.pathname);
    return route ? `${route.path}${url.search}` : null;
  } catch {
    return null;
  }
}
