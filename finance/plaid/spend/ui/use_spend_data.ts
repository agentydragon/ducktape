import { useEffect, useState } from "react";

import {
  redirectToDashboardLogin,
  streamStatusLabel,
  useEventStream,
  type EventStreamState,
  type StreamHealth,
} from "../../../../dashboard/frontend/event_stream";
import type { SpendConfigurationView, SpendTransactionsView, SpendView } from "./schema";
import type { EstimatePeriodId, SpendTab, TransactionPeriodId } from "./types";

export function useSpendData({
  activeTab,
  selectedEstimatePeriodId,
  transactionPeriodId,
  stream,
  enabled = true,
}: {
  activeTab: SpendTab;
  selectedEstimatePeriodId: EstimatePeriodId | null;
  transactionPeriodId: TransactionPeriodId;
  stream?: EventStreamState<SpendView>;
  enabled?: boolean;
}) {
  const estimateQuery = selectedEstimatePeriodId ? `?estimate_period_id=${selectedEstimatePeriodId}` : "";
  const ownStream = useEventStream<SpendView>(`/api/spend/v2/events${estimateQuery}`, stream === undefined && enabled);
  const activeStream = stream ?? ownStream;
  const view = activeStream.view;
  const health: StreamHealth | null = activeStream.health;
  const connectionState = streamStatusLabel(activeStream, "Spend");
  const error = activeStream.error;
  const [configuration, setConfiguration] = useState<SpendConfigurationView | null>(null);
  const [configurationLoading, setConfigurationLoading] = useState(false);
  const [configurationError, setConfigurationError] = useState<string | null>(null);
  const [transactions, setTransactions] = useState<SpendTransactionsView | null>(null);
  const [transactionsLoading, setTransactionsLoading] = useState(false);
  const [transactionsError, setTransactionsError] = useState<string | null>(null);
  const viewRevision = activeStream.revision;
  const spending = view?.spending;
  const allowance = spending?.status === "complete" ? spending.allowance : null;
  const estimatePeriodId =
    selectedEstimatePeriodId ??
    (allowance?.status === "active" && allowance.forecast.basis_period.id === "rolling_30d"
      ? "rolling_30d"
      : "rolling_7d");

  useEffect(() => {
    if (!enabled || activeTab !== "configuration" || configuration != null) return;
    let mounted = true;
    const load = async () => {
      setConfigurationLoading(true);
      setConfigurationError(null);
      try {
        const response = await fetch("/api/spend/v1/configuration", {
          cache: "no-store",
          credentials: "same-origin",
        });
        if (response.status === 401) {
          redirectToDashboardLogin();
          return;
        }
        if (!response.ok) throw new Error(`Configuration request returned ${response.status}`);
        const data: SpendConfigurationView = await response.json();
        if (mounted) setConfiguration(data);
      } catch (cause) {
        if (mounted) setConfigurationError(cause instanceof Error ? cause.message : "Configuration request failed");
      } finally {
        if (mounted) setConfigurationLoading(false);
      }
    };
    void load();
    return () => {
      mounted = false;
    };
  }, [activeTab, configuration, enabled]);

  useEffect(() => {
    if (!enabled || activeTab !== "transactions") return;
    const controller = new AbortController();
    const requestedPeriod = transactionPeriodId;
    const load = async () => {
      setTransactionsLoading(true);
      setTransactionsError(null);
      try {
        const response = await fetch(`/api/spend/v2/transactions?period=${requestedPeriod}`, {
          cache: "no-store",
          credentials: "same-origin",
          signal: controller.signal,
        });
        if (response.status === 401) {
          redirectToDashboardLogin();
          return;
        }
        if (!response.ok) throw new Error(`Transactions request returned ${response.status}`);
        const data: SpendTransactionsView = await response.json();
        if (!controller.signal.aborted) setTransactions(data);
      } catch (cause) {
        if (!controller.signal.aborted) {
          setTransactionsError(cause instanceof Error ? cause.message : "Transactions request failed");
        }
      } finally {
        if (!controller.signal.aborted) setTransactionsLoading(false);
      }
    };
    void load();
    return () => controller.abort();
  }, [activeTab, transactionPeriodId, viewRevision, enabled]);

  const estimatePending =
    selectedEstimatePeriodId != null &&
    allowance?.status === "active" &&
    allowance.forecast.basis_period.id !== selectedEstimatePeriodId;

  return {
    view,
    connectionState,
    error,
    health,
    configuration,
    configurationLoading,
    configurationError,
    transactions,
    transactionsLoading,
    transactionsError,
    estimatePeriodId,
    estimatePending,
  };
}
