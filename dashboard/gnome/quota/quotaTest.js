import GLib from "gi://GLib";
import Clutter from "gi://Clutter";
import Atk from "gi://Atk";

import { exportShellTest } from "./shellTest.js";

function decodeBytes(bytes) {
  return new TextDecoder().decode(typeof bytes.get_data === "function" ? bytes.get_data() : bytes);
}

export function exportQuotaShellTest(indicator, { setNow, tintClasses, quotaRowText }) {
  return exportShellTest("quota-shell-test.xml", indicator.menu, {
    GetIndicatorVisible: () => indicator.mapped,
    ActivateSignIn: () => {
      if (!indicator._signInItem.visible) return false;
      indicator._signInItem.activate(null);
      return true;
    },
    Reload: (path) => {
      const [ok, bytes] = GLib.file_get_contents(path);
      if (!ok) throw new Error(`fixture not readable: ${path}`);
      indicator._loadFixtureView(decodeBytes(bytes));
    },
    SetStreamStatus: (status, error) => indicator._setStreamState(status, error),
    SetSourceState: (sourceHealth, sourceDetail, freshness) => {
      indicator._sourceHealth = sourceHealth;
      indicator._sourceDetail = sourceDetail;
      indicator._freshness = freshness;
      indicator._renderPanel();
      indicator._renderPopup();
    },
    GetBalanceText: (provider) => indicator._readingText(provider, "balanceRow"),
    GetGrantText: (provider) => indicator._readingText(provider, "grantRow"),
    GetReadingGroups: (provider) =>
      JSON.stringify(
        indicator._providers
          .find(({ id }) => id === provider)
          ?.readingSections.map((section) => ({
            header: section.header?.label.get_text() ?? "",
            balance: section.balanceRow.visible ? section.balanceRow._summaryLabel.get_text() : "",
            grants: section.grantRow.visible ? section.grantRow._lines.join("\n") : "",
          })) ?? []
      ),
    GetStatusText: (provider) =>
      indicator._providers.find(({ id }) => id === provider)?.statusRow?._summaryLabel.get_text() ?? "",
    GetBurnText: (provider) =>
      indicator._providers.find(({ id }) => id === provider)?.burnRow?._summaryLabel.get_text() ?? "",
    GetSpendText: (provider) =>
      indicator._providers.find(({ id }) => id === provider)?.spendRow?._summaryLabel.get_text() ?? "",
    GetRowPositions: (provider) => {
      const p = indicator._providers.find(({ id }) => id === provider);
      if (!p) return "{}";
      return JSON.stringify({
        status: p.statusRow.get_transformed_position()[1],
        balance: p.readingSections[0].balanceRow.get_transformed_position()[1],
        spend: p.spendRow.get_transformed_position()[1],
        window: p.windowRows[0].get_transformed_position()[1],
      });
    },
    GetResetText: (provider) => {
      const p = indicator._providers.find(({ id }) => id === provider);
      return p?.resetDetailsItem.visible
        ? p.resetDetailsItem.label.get_text()
        : (p?.resetRow._summaryLabel.get_text() ?? "");
    },
    SetResetDetailsOpen: (provider, open) => {
      const item = indicator._providers.find(({ id }) => id === provider)?.resetDetailsItem;
      if (!item?.visible) return false;
      if (open) item.menu.open(false);
      else item.menu.close(false);
      return item.menu.isOpen;
    },
    GetResetDetailsText: (provider) =>
      indicator._providers
        .find(({ id }) => id === provider)
        ?.resetDetailsItem?._detailRows.map((row) => row.label.get_text())
        .join("\n") ?? "",
    GetPanelText: (provider) => indicator._providers.find(({ id }) => id === provider)?.paceLabel?.get_text() ?? "",
    GetPanelTint: (provider) => {
      const paceLabel = indicator._providers.find(({ id }) => id === provider)?.paceLabel;
      return tintClasses.find((tint) => paceLabel?.has_style_class_name(tint)) ?? "";
    },
    GetPanelIconTint: (provider) => {
      const account = indicator._providers.find(({ id }) => id === provider);
      const icon = indicator._providers.find(
        ({ providerId, icon }) => providerId === account?.providerId && icon
      )?.icon;
      return tintClasses.find((tint) => icon?.has_style_class_name(tint)) ?? "";
    },
    GetPanelProviders: () =>
      JSON.stringify(indicator._providers.filter((provider) => provider.icon).map(({ id }) => id)),
    SetDetailsOpen: (provider, open) => {
      const menu = indicator._providers.find(({ id }) => id === provider)?.detailsItem.menu;
      if (open) menu.open(false);
      else menu.close(false);
    },
    ActivateMeter: (provider, index) => {
      const p = indicator._providers.find(({ id }) => id === provider);
      const track = p?.windowRows[index]?._quotaBar.track;
      if (!track?.visible) return false;
      const [x, y] = track.get_transformed_position();
      const [width, height] = track.get_transformed_size();
      const hit = global.stage.get_actor_at_pos(Clutter.PickMode.REACTIVE, x + width / 2, y + height / 2);
      if (hit !== p.detailsItem) return false;
      p.detailsItem.activate(null);
      return true;
    },
    GetDetailsOpen: (provider) =>
      indicator._providers.find(({ id }) => id === provider)?.detailsItem.menu.isOpen ?? false,
    GetDetailsText: (provider) =>
      indicator._providers
        .find(({ id }) => id === provider)
        ?.detailsItem?._detailRows.map((row) => row.label.get_text())
        .join("\n") ?? "",
    GetConnectionDetails: () =>
      indicator._connectionErrorRow.visible ? indicator._connectionErrorRow._summaryLabel.get_text() : "",
    GetEmptyLabelText: () => (indicator._emptyLabel.visible ? indicator._emptyLabel.get_text() : ""),
    GetHeaderText: (provider) => {
      const item = indicator._providers.find(({ id }) => id === provider)?.header;
      return item?.label.get_text() ?? "";
    },
    GetWindowRows: (provider) => {
      const rows = indicator._providers
        .find(({ id }) => id === provider)
        ?.windowRows.filter((row) => row.visible)
        .map((row) => quotaRowText(row));
      return JSON.stringify(rows ?? []);
    },
    GetWindowColumnPositions: (provider) => {
      const rows = indicator._providers.find(({ id }) => id === provider)?.windowRows ?? [];
      return JSON.stringify(
        rows
          .filter((row) => row.visible)
          .map((row) => ({
            usage: row._usageLabel.get_transformed_position()[0],
            reset: row._resetLabel.get_transformed_position()[0],
            forecast: row._forecastLabel.get_transformed_position()[0],
            forecastLines: row._forecastLabel.clutter_text.get_layout().get_line_count(),
          }))
      );
    },
    GetGrantColumnPositions: (provider) => {
      const sections = indicator._providers.find(({ id }) => id === provider)?.readingSections ?? [];
      return JSON.stringify(
        sections
          .flatMap((section) => section.grantRow._grantRows)
          .map((row) => ({
            amount: row._amount.get_transformed_position()[0],
            context: row._context.get_transformed_position()[0],
          }))
      );
    },
    GetMeterAccessibility: (provider) =>
      JSON.stringify(
        indicator._providers
          .find(({ id }) => id === provider)
          ?.windowRows.filter((row) => row.visible)
          .map((row) => {
            const accessible = row._quotaBar.track.get_accessible();
            return {
              role: Atk.role_get_name(accessible.get_role()),
              name: accessible.get_name(),
              description: accessible.get_description(),
              value: accessible.accessible_value,
              minimum: accessible.get_minimum_value(),
              maximum: accessible.get_maximum_value(),
            };
          }) ?? []
      ),
    SetSyncState: (lastAttemptAt, nextRetryAt, now) => {
      indicator._lastAttemptAt = lastAttemptAt;
      indicator._nextRetryAt = nextRetryAt;
      indicator._testNow = now;
      indicator._renderPopup();
    },
    GetStreamStatus: () => indicator._statusRow._summaryLabel.get_text(),
    GetMenuText: () =>
      indicator.menu
        ._getMenuItems()
        .filter((item) => item.visible)
        .map((item) => item.label?.get_text() || "")
        .join("\n"),
    SetPresentationTime: (now) => {
      setNow(now);
      indicator._renderPanel();
      indicator._renderPopup();
    },
    SetViewForTest: (view) => indicator._acceptView(view),
    ConnectDaemon: () => indicator._daemon.connect(),
    FetchView: () => indicator._daemon.fetchView(),
    GetCurrentView: () => indicator._remoteView,
    GetDaemonOwner: () => indicator._daemon.proxy?.g_name_owner ?? "",
  });
}
