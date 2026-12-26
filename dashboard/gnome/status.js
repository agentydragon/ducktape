import Gio from "gi://Gio";

import * as Main from "resource:///org/gnome/shell/ui/main.js";
import * as PopupMenu from "resource:///org/gnome/shell/ui/popupMenu.js";

function formatDuration(seconds) {
  const total = Math.max(0, Math.floor(seconds));
  if (!Number.isFinite(total)) return "?";
  if (total < 60) return `${total}s`;
  if (total < 3600) return `${Math.floor(total / 60)}m ${total % 60}s`;
  if (total < 86400) return `${Math.floor(total / 3600)}h ${Math.floor((total % 3600) / 60)}m`;
  return `${Math.floor(total / 86400)}d ${Math.floor((total % 86400) / 3600)}h`;
}

function property(proxy, name) {
  return proxy.get_cached_property(name)?.deep_unpack();
}

function stringProperty(proxy, name, fallback) {
  const value = property(proxy, name);
  return typeof value === "string" ? value : fallback;
}

export function readDashboardProperties(proxy, lastAttemptAt, nextRetryAt, { hasView, previousObservedAt = 0 }) {
  const available = Boolean(proxy.g_name_owner);
  const status = available ? stringProperty(proxy, "Status", "starting") : "offline";
  // A transport change can arrive before the other properties. Never show
  // the previous connection's healthy/current state while disconnected.
  const live = status === "live";
  const observedAt = available ? property(proxy, "ObservedAt") : previousObservedAt;
  const retained = hasView || observedAt > 0;
  return {
    status,
    lastError: available ? stringProperty(proxy, "LastError", "") : "Desktop service unavailable",
    lastAttemptAt,
    nextRetryAt,
    sourceHealth: live ? stringProperty(proxy, "SourceHealth", "unknown") : "unknown",
    sourceDetail: live ? stringProperty(proxy, "SourceDetail", "") : "",
    observedAt: Number.isFinite(observedAt) ? observedAt : 0,
    freshness: live ? stringProperty(proxy, "Freshness", "unknown") : retained ? "cached" : "unknown",
  };
}

export function isConnecting(status) {
  return status === "starting" || status === "connecting";
}

export function formatDesktopTiming(status, lastAttemptAt, nextRetryAt, nowSeconds = Date.now() / 1000) {
  const attempt =
    lastAttemptAt > 0 ? `Last attempt ${formatDuration(nowSeconds - lastAttemptAt)} ago` : "No desktop attempt";
  if (nextRetryAt > 0) return `${attempt} · Retry in ${formatDuration(nextRetryAt - nowSeconds)}`;
  if (status === "authentication-required") return lastAttemptAt > 0 ? attempt : null;
  if (status === "authorizing")
    return lastAttemptAt > 0 ? `${attempt} · Signing in` : "Signing in · no automatic retry";
  if (lastAttemptAt <= 0) return null;
  if (status === "live" || isConnecting(status)) return attempt;
  return `${attempt} · No retry scheduled`;
}

export function dashboardHeader(status) {
  return (
    {
      starting: "Starting desktop client…",
      connecting: "Connecting to Dashboard…",
      offline: "Dashboard offline",
      authorizing: "Waiting for sign-in…",
      "authentication-required": "Sign in to connect this computer",
      live: "Dashboard connected",
    }[status] ?? "Dashboard status unavailable"
  );
}

export function sourceHealthText(sourceHealth, sourceDetail, freshness, observedAt, nowSeconds = Date.now() / 1000) {
  const health =
    {
      healthy: "Source healthy",
      degraded: "Source degraded",
      unavailable: "Source unavailable",
      waiting: "Waiting for first reading",
      unknown: "Source health unknown",
    }[sourceHealth] ?? "Source health unknown";
  const freshnessText =
    {
      current: "current",
      stale: "stale",
      cached: "cached",
      unknown: "freshness unknown",
    }[freshness] ?? "freshness unknown";
  let text = `${health} · ${freshnessText}`;
  if (observedAt > 0) text += ` · observed ${formatDuration(nowSeconds - observedAt)} ago`;
  if (sourceDetail) text += ` · ${sourceDetail}`;
  return text;
}

export function hasCurrentData(status, sourceHealth, freshness) {
  return status === "live" && freshness === "current" && (sourceHealth === "healthy" || sourceHealth === "degraded");
}

export function dashboardStatusText({
  status,
  hasView,
  sourceHealth,
  sourceDetail,
  freshness,
  observedAt,
  lastAttemptAt,
  nextRetryAt,
  nowSeconds = Date.now() / 1000,
}) {
  const lines = [dashboardHeader(status)];
  if (isConnecting(status)) {
    // Health can describe the incoming snapshot while the old one is still on screen.
    if (hasView) {
      const age =
        freshness === "cached" && observedAt > 0 ? ` · observed ${formatDuration(nowSeconds - observedAt)} ago` : "";
      lines.push(`Showing cached data${age}`);
    }
    if (sourceDetail) lines.push(sourceDetail);
  } else {
    lines.push(sourceHealthText(sourceHealth, sourceDetail, freshness, observedAt, nowSeconds));
  }
  lines.push(formatDesktopTiming(status, lastAttemptAt, nextRetryAt, nowSeconds));
  return lines.filter(Boolean).join("\n");
}

export function addDashboardMenuActions(
  menu,
  { openPreferences, session, dashboardUrl, dashboardLabel = "Open in Dashboard", loginVisible = false }
) {
  const login = new PopupMenu.PopupMenuItem("Sign in with Authentik…");
  login.visible = loginVisible;
  login.connect("activate", () => session?.call("Login"));
  menu.addMenuItem(login);

  const refresh = new PopupMenu.PopupMenuItem("Refresh now");
  refresh.connect("activate", () => session?.call("Refresh"));
  menu.addMenuItem(refresh);

  const dashboard = new PopupMenu.PopupMenuItem(dashboardLabel);
  dashboard.connect("activate", () => {
    try {
      if (!Gio.AppInfo.launch_default_for_uri(dashboardUrl, null)) throw new Error("No application accepted the URL");
    } catch (error) {
      logError(error, `Could not open Dashboard URL ${dashboardUrl}`);
      Main.notifyError("Could not open Dashboard", error?.message ?? String(error));
    }
  });
  menu.addMenuItem(dashboard);

  const preferences = new PopupMenu.PopupMenuItem("Preferences…");
  preferences.connect("activate", () => openPreferences());
  menu.addMenuItem(preferences);
  return { login, refresh, dashboard, preferences, setLoginVisible: (visible) => (login.visible = visible) };
}
