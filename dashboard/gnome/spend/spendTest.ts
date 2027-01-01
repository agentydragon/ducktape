import * as Main from "resource:///org/gnome/shell/ui/main.js";

import { actorGeometry, exportShellTest } from "./shellTest.js";

export function exportSpendShellTest(
  indicator: any,
  controls: { getNow(): number | null; advanceClock(seconds: number): void }
): any {
  return exportShellTest("spend-shell-test.xml", indicator.menu, {
    GetIndicatorVisible: () => indicator.mapped,
    Reload: (path: string) => indicator._loadFixtureFile(path),
    AdvanceClock: (seconds: number) => {
      if (controls.getNow() === null || !Number.isFinite(seconds) || seconds <= 0) {
        throw new Error("test clock can only advance by a positive number of seconds");
      }
      controls.advanceClock(seconds);
      indicator._renderPopup();
    },
    OpenPreferences: () => indicator._openPreferences(),
    HideOverview: () => Main.overview.hide(),
    GetOverviewVisible: () => Main.overview.visible,
    GetPanelLabel: () => indicator._panelText,
    GetPanelState: () => {
      const actors = new Map([
        [indicator._icon, "status"],
        [indicator._label, "balance"],
        [indicator._paceWindowLabel, "pace-window"],
        [indicator._paceLabel, "pace"],
        [indicator._sparkline, "sparkline"],
        [indicator._sparklineUnavailable, "sparkline-unavailable"],
      ]);
      return JSON.stringify({
        items: indicator._box.get_children().map((actor: unknown) => actors.get(actor)),
        level: indicator._panelLevel,
        window: indicator._settings.get_string("spend-pace-window"),
        icon_name: indicator._icon.icon_name,
      });
    },
    GetDaemonOwner: () => indicator._daemon.proxy?.g_name_owner || "",
    GetMenuText: () =>
      indicator.menu
        ._getMenuItems()
        .filter((item: any) => item.visible)
        .map((item: any) => item.label?.get_text() || "")
        .join("\n"),
    GetSparklineGeometry: () => actorGeometry(indicator._sparkline),
  });
}
