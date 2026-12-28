// Type-only shim for the flattened import in the importing module:
// the shipped zip flattens every module to the root, so runtime code
// imports "./statu.js"; tsc resolves that
// relative to this file, so re-export from the real package path.
export {
  DaemonProxy,
  DashboardProperties,
  formatDuration,
  readDashboardProperties,
  isConnecting,
  formatDesktopTiming,
  dashboardHeader,
  sourceHealthText,
  hasCurrentData,
  DashboardStatusOptions,
  dashboardStatusText,
  DashboardMenuActions,
  addDashboardMenuActions,
} from "../status.js";
