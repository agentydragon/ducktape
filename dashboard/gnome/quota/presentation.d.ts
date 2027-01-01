// Type-only shim for the flattened import in the importing module:
// the shipped zip flattens every module to the root, so runtime code
// imports "./presentatio.js"; tsc resolves that
// relative to this file, so re-export from the real package path.
export {
  Tint,
  roundHalfToEven,
  quotaMeterText,
  formatDuration,
  formatAge,
  formatClock,
  formatPeakInterval,
  formatDeadline,
  showResetCredits,
  formatResetCreditSummary,
  formatKnownResetExpiries,
  formatMultiplier,
  formatUsd,
  formatUsdWhole,
  formatExtraSpend,
  formatExtraSpendExact,
  extraSpendHasHiddenFraction,
  formatSummaryUsd,
  staleObservationAt,
  WindowTiming,
  refreshWindowTiming,
  quotaActivity,
} from "../../shared/presentation.js";
