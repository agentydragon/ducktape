import { describe, expect, it } from "vitest";

import { canonicalDashboardReturnTarget, dashboardRouteForPath, dashboardRoutes } from "./routes";

describe("dashboard routes", () => {
  it("defines one path for each spending tab and the AI quota page", () => {
    expect(dashboardRouteForPath("/aiquota")).toBe(dashboardRoutes.aiquota);
    expect(dashboardRouteForPath("/spending/transactions")).toBe(dashboardRoutes.transactions);
    expect(dashboardRouteForPath("/spending/configuration")).toBe(dashboardRoutes.configuration);
    expect(dashboardRouteForPath("/spending/sustainability")).toBe(dashboardRoutes.sustainability);
    expect(dashboardRouteForPath("/spending/net-worth")).toBe(dashboardRoutes.netWorth);
    expect(dashboardRouteForPath("/quotas")).toBeNull();
    expect(dashboardRouteForPath("/unknown")).toBeNull();
  });

  it("restores only same-origin dashboard routes after authentication", () => {
    const origin = "https://dashboard.test";
    expect(canonicalDashboardReturnTarget("/spending/transactions?period=rolling_7d", origin)).toBe(
      "/spending/transactions?period=rolling_7d"
    );
    expect(canonicalDashboardReturnTarget("/spending?window_days=30#/sustainability", origin)).toBe(
      "/spending?window_days=30"
    );
    expect(canonicalDashboardReturnTarget("/quotas", origin)).toBeNull();
    expect(canonicalDashboardReturnTarget("//attacker.test/", origin)).toBeNull();
    expect(canonicalDashboardReturnTarget("/api/session", origin)).toBeNull();
    expect(canonicalDashboardReturnTarget("https://attacker.test/spending", origin)).toBeNull();
  });
});
