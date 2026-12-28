import GLib from "gi://GLib";
import Clutter from "gi://Clutter";
import Atk from "gi://Atk";

import { actorTree, exportShellTest } from "../../gnome/shellTest";

function decodeBytes(bytes: Uint8Array | { get_data(): Uint8Array }): string {
  return new TextDecoder().decode("get_data" in bytes ? bytes.get_data() : bytes);
}

export function exportQuotaShellTest(
  indicator: any,
  {
    setNow,
    tintClasses,
    quotaRowText,
  }: { setNow: (now: number) => void; tintClasses: string[]; quotaRowText: (row: unknown) => string }
): any {
  function readingGroups(provider) {
    const sections = indicator._providers.find(({ id }) => id === provider)?.readingSections ?? [];
    return sections.map((section) => ({
      header: section.header?.label.get_text() ?? "",
      balance: section.balanceRow.visible ? section.balanceRow.label.get_text() : "",
      grants: section.grantRows.map((row) => row.accessible_name).join("\n"),
    }));
  }

  function detailRow(provider, row) {
    const p = indicator._providers.find(({ id }) => id === provider);
    if (!p) return null;
    if (row.startsWith("grant:"))
      return p.readingSections.flatMap((section) => section.grantRows)[Number(row.slice(6))];
    return {
      header: p.header,
      meters: p.meterRow,
      status: p.statusRow,
      resets: p.resetRow,
      spend: p.spendRow,
      burn: p.burnRow,
      balance: p.readingSections[0].balanceRow,
    }[row];
  }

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
    GetBalanceText: (provider) =>
      readingGroups(provider)
        .map((group) => group.balance)
        .filter(Boolean)
        .join("\n"),
    GetGrantText: (provider) =>
      readingGroups(provider)
        .map((group) => group.grants)
        .filter(Boolean)
        .join("\n"),
    GetReadingGroups: (provider) => JSON.stringify(readingGroups(provider)),
    GetStatusText: (provider) =>
      indicator._providers.find(({ id }) => id === provider)?.statusRow?.label.get_text() ?? "",
    GetBurnText: (provider) => indicator._providers.find(({ id }) => id === provider)?.burnRow?.label.get_text() ?? "",
    GetSpendText: (provider) =>
      indicator._providers.find(({ id }) => id === provider)?.spendRow?.label.get_text() ?? "",
    GetRowPositions: (provider) => {
      const p = indicator._providers.find(({ id }) => id === provider);
      if (!p) return "{}";
      return JSON.stringify({
        status: p.statusRow.get_transformed_position()[1],
        balance: p.readingSections[0].balanceRow.get_transformed_position()[1],
        spend: p.spendRow.get_transformed_position()[1],
        window: p.meterRow.get_transformed_position()[1],
      });
    },
    GetResetText: (provider) => detailRow(provider, "resets")?.label.get_text() ?? "",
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
    GetPanelTree: () => JSON.stringify(actorTree(indicator._panelBox)),
    GetPanelProviders: () =>
      JSON.stringify(indicator._providers.filter((provider) => provider.icon).map(({ id }) => id)),
    SetDetailsOpen: (provider, row, open) => {
      const item = detailRow(provider, row);
      if (!item?.visible || !item.reactive) return false;
      if (open) item.menu.open(false);
      else item.menu.close(false);
      return item.menu.isOpen;
    },
    ActivateMeter: (provider, index) => {
      const p = indicator._providers.find(({ id }) => id === provider);
      const track = p?.windowRows[index]?._quotaBar.track;
      if (!track?.visible) return false;
      const [x, y] = track.get_transformed_position();
      const [width, height] = track.get_transformed_size();
      const hit = global.stage.get_actor_at_pos(Clutter.PickMode.REACTIVE, x + width / 2, y + height / 2);
      if (hit !== p.meterRow) return false;
      p.meterRow.activate(null);
      return true;
    },
    GetDetailsOpen: (provider, row) => detailRow(provider, row)?.menu.isOpen ?? false,
    GetDetailsText: (provider, row) =>
      detailRow(provider, row)
        ?._detailRows.map((detail) =>
          detail._field ? `${detail._field.get_text()}: ${detail.label.get_text()}` : detail.label.get_text()
        )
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
          .flatMap(({ grantHeader, grantRows }) => (grantHeader ? [grantHeader, ...grantRows] : []))
          .map((row) => ({
            cells: [row._grantLabel, row._amount, row._context].map((cell) => cell.get_text()),
            amountEnd: row._amount.get_transformed_position()[0] + row._amount.clutter_text.position_to_coords(-1)[1],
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
    SetViewForTest: (view) =>
      indicator._acceptView(view, (data) => {
        if (!data || !Array.isArray(data.providers)) throw new Error("invalid AIQuota view");
      }),
    ConnectDaemon: () => indicator._daemon.connect(),
    FetchView: () => indicator._daemon.fetchView(),
    GetCurrentView: () => indicator._remoteView,
    GetDaemonOwner: () => indicator._daemon.proxy?.g_name_owner ?? "",
  });
}
