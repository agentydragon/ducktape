import GLib from "gi://GLib";
import GObject from "gi://GObject";
import Gio from "gi://Gio";
import St from "gi://St";
import Clutter from "gi://Clutter";
import Pango from "gi://Pango";
import Atk from "gi://Atk";

import { ViewDaemon } from "./dbus.js";
import { exportShellTest } from "./shellTest.js";
import {
  addDashboardMenuActions,
  dashboardHeader,
  formatDesktopTiming,
  hasCurrentData,
  readDashboardProperties,
  sourceHealthText,
} from "./status.js";
import * as PanelMenu from "resource:///org/gnome/shell/ui/panelMenu.js";
import * as PopupMenu from "resource:///org/gnome/shell/ui/popupMenu.js";
import {
  formatAge as sharedFormatAge,
  formatExtraSpend as sharedFormatExtraSpend,
  formatExtraSpendExact,
  formatSummaryUsd,
  extraSpendHasHiddenFraction,
  refreshWindowTiming,
  showResetCredits,
  quotaActivity,
  staleObservationAt,
  formatClock,
  formatDuration as sharedFormatDuration,
  formatDeadline,
  formatMultiplier,
  formatPeakInterval,
  formatResetCreditSummary,
  formatKnownResetExpiries,
  roundHalfToEven,
} from "./presentation.js";

let fixtureNowMs = null;

function nowMs() {
  return fixtureNowMs ?? Date.now();
}

const TINT_CLASSES = [
  "quota-cool",
  "quota-ok",
  "quota-warn",
  "quota-hot",
  "quota-unknown",
  "quota-stale",
  "quota-error",
];
function escapeMarkup(value) {
  return GLib.markup_escape_text(String(value), -1);
}

function quotaRowText(row) {
  return [
    `${row._summaryLabel.get_text()} ${row._usageLabel.get_text()}`,
    row._resetLabel.get_text(),
    row._forecastLabel.get_text(),
  ]
    .filter(Boolean)
    .join("  ");
}

function decodeBytes(bytes) {
  return new TextDecoder().decode(typeof bytes.get_data === "function" ? bytes.get_data() : bytes);
}

function errorMessage(error) {
  return error?.message ?? String(error);
}

function formatDuration(seconds) {
  if (seconds == null || !Number.isFinite(seconds)) return "?";
  return sharedFormatDuration(seconds);
}

function withLiveReset(state, stale = false) {
  return state ? refreshWindowTiming(state, nowMs(), stale) : state;
}

function formatAge(seconds) {
  if (seconds == null || !Number.isFinite(seconds)) return "?";
  return sharedFormatAge(seconds);
}

// The server selects the display snapshot; the desktop only formats its age.
function effectiveState(state) {
  const staleSince = staleObservationAt(state.observedAtMs, state.staleSince, state.staleAtMs, nowMs());
  const staleAge = staleSince != null ? Math.max(0, (nowMs() - staleSince) / 1000) : null;
  return { ...state, staleAge };
}

function formatCompactDollars(usd) {
  if (usd >= 1000) {
    const k = usd / 1000;
    return `$${k >= 10 ? Math.round(k) : Math.round(k * 10) / 10}k`;
  }
  return formatSummaryUsd(usd);
}

function formatExtraSpend(extra, enabled = false) {
  if (!extra) return null;
  return sharedFormatExtraSpend(extra.used_usd, extra.monthly_limit_usd, enabled);
}

function formatBankedResets(count, expiries, expiryLookupFailed, now, details = false) {
  if (count == null) return null;
  return formatResetCreditSummary(count, expiries ?? [], expiryLookupFailed, now, details);
}

function isApiProvider(providerId) {
  providerId = providerId.split(":", 1)[0];
  return providerId === "openai_platform" || providerId === "anthropic_platform";
}

function formatExpiry(expiry, details = false) {
  if (expiry == null) return "expiry unknown";
  return `expires ${formatDeadline(expiry, new Date(nowMs()), details) ?? "expiry unknown"}`;
}

function formatGrant(grant, details = false, includeGroup = false) {
  const parts = [];
  if (details) {
    const facts = [];
    if (!grant.original_repeats_remaining) facts.push(`original ${grant.original}`);
    if (grant.exact_remaining) facts.push(`exact remaining ${grant.exact_remaining}`);
    if (grant.expires_at) facts.push(formatExpiry(grant.expires_at, true));
    if (grant.scope_detail && grant.scope_detail !== grant.scope) facts.push(`scope: ${grant.scope_detail}`);
    if (facts.length === 0) return "";
    if (includeGroup && grant.group) parts.push(grant.group);
    parts.push(`${grant.label}: ${facts.join(" · ")}`);
  } else {
    if (includeGroup && grant.group) parts.push(grant.group);
    parts.push(`${grant.label}: ${grant.remaining} left`);
    parts.push(formatExpiry(grant.expires_at));
    if (grant.scope) parts.push(`scope: ${grant.scope}`);
    if (grant.status) parts.push(grant.status);
  }
  return parts.join(" · ");
}

function readingGroups(state) {
  const groups = new Map();
  for (const [kind, readings] of [
    ["balances", state.balances],
    ["grants", state.grants],
  ]) {
    for (const reading of readings) {
      const name = reading.group || null;
      if (!groups.has(name)) groups.set(name, { name, balances: [], grants: [] });
      groups.get(name)[kind].push(reading);
    }
  }
  return groups.size ? [...groups.values()] : [{ name: null, balances: [], grants: [] }];
}

function balanceStaleSince(balance) {
  return staleObservationAt(
    balance.observed_at ? new Date(balance.observed_at).getTime() : null,
    balance.stale_since ? new Date(balance.stale_since).getTime() : null,
    balance.stale_at ? new Date(balance.stale_at).getTime() : null,
    nowMs()
  );
}

function headerBalance(group) {
  if (group.balances.length !== 1) return null;
  const balance = group.balances[0];
  return balanceStaleSince(balance) != null || balance.error ? null : balance;
}

// Peak-burn formatting. The policy (is it peak, which windows are next) is
// decided in aiquota/peak_windows.py and delivered as state.burn; this only
// formats it. Instants arrive absolute and are shown in the viewer's local
// zone — the whole point, since vendors publish these in their own.
function burnChangesAt(burn) {
  const first = burn?.upcoming?.[0];
  if (!first) return null;
  return new Date(burn.in_peak ? first.end : first.start);
}

function formatBurnSummary(burn) {
  const changesAt = burnChangesAt(burn);
  if (!changesAt) return null;
  const until = formatDuration(Math.max(0, (changesAt.getTime() - nowMs()) / 1000));
  if (burn.in_peak) {
    const scope = burn.applies_to ? ` · ${burn.applies_to}` : "";
    return `🔥 ${formatMultiplier(burn.multiplier)} burn until ${formatClock(changesAt)} (${until})${scope}`;
  }
  return `${formatMultiplier(burn.multiplier)} burn · next ${formatMultiplier(burn.peak_multiplier)} in ${until}`;
}

function formatPeakSchedule(burn) {
  if (!burn?.upcoming.length) return null;
  return `${formatMultiplier(burn.peak_multiplier)}: ${burn.upcoming.map(formatPeakInterval).join("  ")}`;
}

function clamp01(value) {
  if (value == null || !Number.isFinite(value)) return null;
  return Math.max(0, Math.min(1, value));
}

function emptyProviderState() {
  return {
    label: "",
    balances: [],
    grants: [],
    windows: [],
    errorSummary: null,
    errorDetail: null,
    extraSpend: null,
    monthlyExtraSpend: null,
    availableResetCredits: null,
    availableResetCreditExpiries: [],
    resetCreditExpiryLookupFailed: false,
    currentlyOverPlan: false,
    paidCreditsActive: false,
    // Peak-burn schedule from the Python view model; null when the provider has none.
    burn: null,
    staleSince: null,
    summaryTint: "unknown",
    summaryIndex: null,
  };
}

// Descriptor for each provider. All runtime state (UI elements, fetch state)
// is attached at init time and referenced by id.
const PROVIDER_DEFS = [
  { id: "claude", label: "Claude", iconFile: "claude-symbolic.svg" },
  { id: "codex", label: "Codex", iconFile: "openai-symbolic.svg" },
  { id: "openai_platform", label: "OpenAI API", iconFile: "openai-symbolic.svg" },
  { id: "anthropic_platform", label: "Anthropic API", iconFile: "claude-symbolic.svg" },
  { id: "zai", label: "z.ai", iconFile: "zai-symbolic.svg" },
];

export const QuotaIndicator = GObject.registerClass(
  class QuotaIndicator extends PanelMenu.Button {
    _init(settings, extensionPath, openPreferences, busAddress, session) {
      super._init(0.0, "AI Quota Tracker", false);

      this._iconsDir = `${extensionPath}/icons`;
      this._openPreferences = openPreferences;
      this._session = session;
      this._settings = settings;
      this._settingsChangedId = this._settings.connect("changed", (_settings, key) => {
        if (key === "panel-show-pace-unit") this._renderPanel();
        if (key === "popup-use-exhaustion-icon" || key === "popup-show-reset-in") this._renderPopup();
      });
      this._displayTickId = null;
      this._destroyed = false;
      const disconnected = (error) => this._connectionFailed(error);
      this._daemon = new ViewDaemon({
        name: "works.allegedly.Dashboard",
        path: "/works/allegedly/Dashboard/Quota",
        interfaceFile: "quota.xml",
        busAddress,
        timeoutMs: 15000,
        onView: (rawView) => {
          this._daemon.viewGetter.cancel();
          this._acceptView(rawView);
        },
        onProperties: this._readProperties.bind(this),
        onOwnerChanged: (proxy) => {
          if (proxy.g_name_owner) this._setStreamState("connecting", "");
        },
        onConnectError: disconnected,
        onReadError: disconnected,
      });
      this._streamStatus = "starting";
      this._streamError = "";
      this._sourceHealth = "unknown";
      this._sourceDetail = "";
      this._observedAt = 0;
      this._freshness = "unknown";
      this._lastAttemptAt = 0;
      this._nextRetryAt = 0;
      this._testNow = null;
      this._remoteView = "";
      this._statusRow = null;

      const fixturePath = GLib.getenv("AI_QUOTA_FIXTURE");
      if (fixturePath) {
        this._fixtureMode = true;
        this._streamStatus = "live";
        this._streamError = "";
        this._sourceHealth = "healthy";
        this._sourceDetail = "";
        this._observedAt = 0;
        this._freshness = "current";
        const [ok, bytes] = GLib.file_get_contents(fixturePath);
        if (!ok) throw new Error(`fixture not readable: ${fixturePath}`);
        this._initUI({});
        this._loadFixtureView(decodeBytes(bytes));
        this._exportTestInterface();
        return;
      }

      fixtureNowMs = null;
      this._fixtureMode = false;
      // The daemon view is the source of truth for provider visibility.
      // Start empty so an unconfigured provider (for example z.ai when using
      // the remote API) is never shown as a misleading empty entry.
      this._initUI({});
      if (GLib.getenv("DASHBOARD_TEST") === "1") this._exportTestInterface();
      this._daemon.connect();
    }

    // Set up per-provider state, build panel + popup, wire menu open handler.
    _initUI(shows) {
      // _providers: array of enabled provider descriptors with their runtime state and UI refs.
      this._providers = PROVIDER_DEFS.filter(({ id }) => shows[id]).map((def) => ({
        ...def,
        providerId: def.id,
        accountId: null,
        state: emptyProviderState(),
        icon: null,
        paceLabel: null,
        header: null,
        windowRows: [],
      }));

      this._buildPanel();
      this._buildPopup();
      this._menuOpenId = this.menu.connect("open-state-changed", (_menu, open) => {
        if (open) {
          this._renderPopup();
        }
      });
      this._startDisplayTick();
    }

    _loadFixtureView(rawView) {
      this._streamStatus = "live";
      this._streamError = "";
      this._sourceHealth = "healthy";
      this._sourceDetail = "";
      this._freshness = "current";
      this._lastAttemptAt = 0;
      this._nextRetryAt = 0;
      this._testNow = null;
      this._acceptView(rawView);
    }

    _exportTestInterface() {
      this._unexportTestInterface = exportShellTest("quota-shell-test.xml", this.menu, {
        GetIndicatorVisible: () => this.mapped,
        ActivateSignIn: () => {
          if (!this._signInItem.visible) return false;
          this._signInItem.activate(null);
          return true;
        },
        Reload: (path) => {
          const [ok, bytes] = GLib.file_get_contents(path);
          if (!ok) throw new Error(`fixture not readable: ${path}`);
          this._loadFixtureView(decodeBytes(bytes));
        },
        SetStreamStatus: (status, error) => this._setStreamState(status, error),
        GetBalanceText: (provider) => this._readingText(provider, "balanceRow"),
        GetGrantText: (provider) => this._readingText(provider, "grantRow"),
        GetReadingGroups: (provider) =>
          JSON.stringify(
            this._providers
              .find(({ id }) => id === provider)
              ?.readingSections.map((section) => ({
                header: section.header?.label.get_text() ?? "",
                balance: section.balanceRow.visible ? section.balanceRow._summaryLabel.get_text() : "",
                grants: section.grantRow.visible ? section.grantRow._lines.join("\n") : "",
              })) ?? []
          ),
        GetStatusText: (provider) =>
          this._providers.find(({ id }) => id === provider)?.statusRow?._summaryLabel.get_text() ?? "",
        GetBurnText: (provider) =>
          this._providers.find(({ id }) => id === provider)?.burnRow?._summaryLabel.get_text() ?? "",
        GetSpendText: (provider) =>
          this._providers.find(({ id }) => id === provider)?.spendRow?._summaryLabel.get_text() ?? "",
        GetRowPositions: (provider) => {
          const p = this._providers.find(({ id }) => id === provider);
          if (!p) return "{}";
          return JSON.stringify({
            status: p.statusRow.get_transformed_position()[1],
            balance: p.readingSections[0].balanceRow.get_transformed_position()[1],
            spend: p.spendRow.get_transformed_position()[1],
            window: p.windowRows[0].get_transformed_position()[1],
          });
        },
        GetResetText: (provider) => {
          const p = this._providers.find(({ id }) => id === provider);
          return p?.resetDetailsItem.visible
            ? p.resetDetailsItem.label.get_text()
            : (p?.resetRow._summaryLabel.get_text() ?? "");
        },
        SetResetDetailsOpen: (provider, open) => {
          const item = this._providers.find(({ id }) => id === provider)?.resetDetailsItem;
          if (!item?.visible) return false;
          if (open) item.menu.open(false);
          else item.menu.close(false);
          return item.menu.isOpen;
        },
        GetResetDetailsText: (provider) =>
          this._providers
            .find(({ id }) => id === provider)
            ?.resetDetailsItem?._detailRows.map((row) => row.label.get_text())
            .join("\n") ?? "",
        GetPanelText: (provider) => this._providers.find(({ id }) => id === provider)?.paceLabel?.get_text() ?? "",
        GetPanelTint: (provider) => {
          const paceLabel = this._providers.find(({ id }) => id === provider)?.paceLabel;
          return TINT_CLASSES.find((tint) => paceLabel?.has_style_class_name(tint)) ?? "";
        },
        GetPanelIconTint: (provider) => {
          const account = this._providers.find(({ id }) => id === provider);
          const icon = this._providers.find(({ providerId, icon }) => providerId === account?.providerId && icon)?.icon;
          return TINT_CLASSES.find((tint) => icon?.has_style_class_name(tint)) ?? "";
        },
        GetPanelProviders: () =>
          JSON.stringify(this._providers.filter((provider) => provider.icon).map(({ id }) => id)),
        SetDetailsOpen: (provider, open) => {
          const menu = this._providers.find(({ id }) => id === provider)?.detailsItem.menu;
          if (open) menu.open(false);
          else menu.close(false);
        },
        ActivateMeter: (provider, index) => {
          const p = this._providers.find(({ id }) => id === provider);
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
          this._providers.find(({ id }) => id === provider)?.detailsItem.menu.isOpen ?? false,
        GetDetailsText: (provider) =>
          this._providers
            .find(({ id }) => id === provider)
            ?.detailsItem?._detailRows.map((row) => row.label.get_text())
            .join("\n") ?? "",
        GetConnectionDetails: () =>
          this._connectionErrorRow.visible ? this._connectionErrorRow._summaryLabel.get_text() : "",
        GetEmptyLabelText: () => (this._emptyLabel.visible ? this._emptyLabel.get_text() : ""),
        GetHeaderText: (provider) => {
          const item = this._providers.find(({ id }) => id === provider)?.header;
          return item?.label.get_text() ?? "";
        },
        GetWindowRows: (provider) => {
          const rows = this._providers
            .find(({ id }) => id === provider)
            ?.windowRows.filter((row) => row.visible)
            .map((row) => quotaRowText(row));
          return JSON.stringify(rows ?? []);
        },
        GetWindowColumnPositions: (provider) => {
          const rows = this._providers.find(({ id }) => id === provider)?.windowRows ?? [];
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
          const sections = this._providers.find(({ id }) => id === provider)?.readingSections ?? [];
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
            this._providers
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
          this._lastAttemptAt = lastAttemptAt;
          this._nextRetryAt = nextRetryAt;
          this._testNow = now;
          this._renderPopup();
        },
        GetStreamStatus: () => this._statusRow._summaryLabel.get_text(),
        GetMenuText: () =>
          this.menu
            ._getMenuItems()
            .filter((item) => item.visible)
            .map((item) => item.label?.get_text() || "")
            .join("\n"),
        SetPresentationTime: (now) => {
          fixtureNowMs = now;
          this._renderPanel();
          this._renderPopup();
        },
        SetViewForTest: (view) => this._acceptView(view),
        ConnectDaemon: () => this._daemon.connect(),
        FetchView: () => this._daemon.fetchView(),
        GetCurrentView: () => this._remoteView,
        GetDaemonOwner: () => this._daemon.proxy?.g_name_owner ?? "",
      });
    }

    _readProperties(proxy, lastAttemptAt, nextRetryAt) {
      const properties = readDashboardProperties(proxy, lastAttemptAt, nextRetryAt, {
        hasView: Boolean(this._remoteView),
        previousObservedAt: this._observedAt,
      });
      this._lastAttemptAt = properties.lastAttemptAt;
      this._nextRetryAt = properties.nextRetryAt;
      this._streamStatus = properties.status;
      this._streamError = properties.lastError;
      this._sourceHealth = properties.sourceHealth;
      this._sourceDetail = properties.sourceDetail;
      this._observedAt = properties.observedAt;
      this._freshness = properties.freshness;
      this._renderPanel();
      this._renderPopup();
    }

    _setStreamState(status, error) {
      this._streamStatus = status;
      this._streamError = error;
      this._renderPanel();
      this._renderPopup();
    }

    _connectionFailed(error) {
      this._streamStatus = "offline";
      this._streamError = errorMessage(error);
      this._sourceHealth = "unknown";
      this._sourceDetail = "";
      this._freshness = this._remoteView ? "cached" : "unknown";
      this._renderPanel();
      this._renderPopup();
    }

    _renderStreamStatus() {
      if (!this._statusRow) return;
      this._statusRow.visible = true;
      const current = hasCurrentData(this._streamStatus, this._sourceHealth, this._freshness);
      if (current) this._statusRow._summaryLabel.add_style_class_name("quota-stream-live");
      else this._statusRow._summaryLabel.remove_style_class_name("quota-stream-live");
      const now = this._testNow ?? nowMs() / 1000;
      const source = sourceHealthText(this._sourceHealth, this._sourceDetail, this._freshness, this._observedAt, now);
      const header = dashboardHeader(this._streamStatus);
      const timing = formatDesktopTiming(this._streamStatus, this._lastAttemptAt, this._nextRetryAt, now);
      this._statusRow._summaryLabel.set_text([header, source, timing].filter(Boolean).join("\n"));
      const authRequired = this._streamStatus === "authentication-required";
      this._actions.setLoginVisible(authRequired);
      const errors = [];
      if (authRequired && this._streamError && this._streamError !== "Dashboard needs you to sign in")
        errors.push(`Sign-in error: ${this._streamError}`);
      if (this._streamStatus === "offline" && this._streamError)
        errors.push(`Desktop sync error: ${this._streamError}`);
      if (this._streamStatus === "live" && this._streamError && this._streamError !== this._sourceDetail)
        errors.push(`Desktop data error: ${this._streamError}`);
      if (this._viewConnectionError) errors.push(`Quota refresh error: ${this._viewConnectionError}`);
      this._connectionErrorRow.visible = errors.length > 0;
      this._connectionErrorRow._summaryLabel.set_text(errors.join("\n"));
    }

    _acceptView(rawView) {
      try {
        if (typeof rawView !== "string" || rawView.length === 0) return;
        const data = JSON.parse(rawView);
        if (!data || !Array.isArray(data.providers)) throw new Error("invalid AIQuota view");
        if (this._fixtureMode) {
          const fixtureTime = Date.parse(data.presentation_at ?? data.fetched_at);
          fixtureNowMs = Number.isFinite(fixtureTime) ? fixtureTime : null;
        }
        this._remoteView = rawView;
        this._loadViewData(data);
        this._renderPanel();
        this._renderPopup();
      } catch (error) {
        this._viewConnectionError = errorMessage(error);
        this._sourceHealth = "unavailable";
        this._sourceDetail = "invalid quota view";
        this._freshness = this._remoteView ? "cached" : "unknown";
        this._renderPanel();
        this._renderPopup();
      }
    }

    _readingText(provider, key) {
      return (
        this._providers
          .find(({ id }) => id === provider)
          ?.readingSections.map((section) => section[key])
          .filter((row) => row.visible)
          .map((row) => (key === "grantRow" ? row._lines.join("\n") : row._summaryLabel.get_text()))
          .join("\n") ?? ""
      );
    }

    _buildPanel() {
      const box = new St.BoxLayout({
        style_class: "quota-indicator",
        y_align: Clutter.ActorAlign.CENTER,
      });
      for (const p of this._providers) {
        p.icon = null;
        p.paceLabel = null;
      }
      for (const def of PROVIDER_DEFS) {
        const accounts = this._providers.filter(
          (provider) => provider.providerId === def.id && !isApiProvider(provider.id)
        );
        if (!accounts.length) continue;

        const providerBox = new St.BoxLayout({ style_class: "quota-provider", y_align: Clutter.ActorAlign.CENTER });
        const accountsBox = new St.BoxLayout({
          style_class: "quota-provider-accounts",
          y_align: Clutter.ActorAlign.CENTER,
        });
        const icon = this._makeIcon(def.iconFile);
        providerBox.add_child(icon);
        providerBox.add_child(accountsBox);
        box.add_child(providerBox);

        accounts.forEach((p, index) => {
          p.icon = index === 0 ? icon : null;
          p.paceLabel = new St.Label({ style_class: "quota-pace", y_align: Clutter.ActorAlign.CENTER });
          accountsBox.add_child(p.paceLabel);
        });
      }
      this._panelBox = box;
      this._emptyLabel = new St.Label({
        text: "AI quota",
        style_class: "quota-empty-label",
        y_align: Clutter.ActorAlign.CENTER,
      });
      box.add_child(this._emptyLabel);
      this.add_child(box);
    }

    _makeIcon(filename) {
      return new St.Icon({
        gicon: Gio.icon_new_for_string(`${this._iconsDir}/${filename}`),
        style_class: "quota-icon",
        y_align: Clutter.ActorAlign.CENTER,
      });
    }

    _buildPopup() {
      this.menu.removeAll();
      this.menu.box.add_style_class_name("quota-popup-content");
      this._statusRow = this._makeTextRow();
      this._statusRow._summaryLabel.add_style_class_name("quota-stream-status");
      this._statusRow._summaryLabel.clutter_text.line_wrap = true;
      this.menu.addMenuItem(this._statusRow);
      this._connectionErrorRow = this._makeTextRow();
      this.menu.addMenuItem(this._connectionErrorRow);
      this._signInItem = { visible: false };
      const subscriptions = this._providers.filter(({ id }) => !isApiProvider(id));
      const apiProviders = this._providers.filter(({ id }) => isApiProvider(id));
      if (subscriptions.length) this._addProviderSection("Subscriptions", subscriptions);
      if (apiProviders.length) this._addProviderSection("API balances", apiProviders);
      this._actions = addDashboardMenuActions(this.menu, {
        openPreferences: this._openPreferences,
        session: this._session,
        dashboardUrl: "https://dashboard.allegedly.works/quotas",
      });
      this._signInItem = this._actions.login;
    }

    _addProviderSection(title, providers) {
      this.menu.addMenuItem(new PopupMenu.PopupSeparatorMenuItem(title));
      for (const p of providers) {
        p.header = new PopupMenu.PopupSeparatorMenuItem(p.state.label || p.label);
        const groups = readingGroups(p.state);
        p.readingSections = groups.map((group) => ({
          name: group.name,
          header: groups.length > 1 && group.name ? new PopupMenu.PopupSeparatorMenuItem(group.name) : null,
          balanceRow: this._makeTextRow(),
          grantRow: this._makeGrantRow(),
        }));
        p.resetRow = this._makeTextRow();
        p.resetDetailsItem = this._makeDetailsSubmenu("Banked resets");
        p.resetDetailsItem.label.clutter_text.line_wrap = true;
        p.resetDetailsItem.label.clutter_text.line_wrap_mode = Pango.WrapMode.WORD_CHAR;
        p.resetDetailsItem.label.clutter_text.ellipsize = 0;
        p.statusRow = this._makeTextRow();
        p.burnRow = this._makeTextRow();
        p.spendRow = this._makeTextRow();
        for (const row of [p.resetRow, p.burnRow, p.spendRow])
          row._summaryLabel.add_style_class_name("quota-popup-secondary");
        p.windowRows = Array.from({ length: Math.max(1, effectiveState(p.state).windows.length) }, () =>
          this._makeQuotaRow("quota")
        );
        p.detailsItem = this._makeDetailsSubmenu("Details");
        p.detailsItem._windowsFirst = effectiveState(p.state).windows.length > 0;
        p.detailsItem._windows = new St.BoxLayout({
          orientation: Clutter.Orientation.VERTICAL,
          x_expand: true,
        });
        for (const row of p.windowRows) p.detailsItem._windows.add_child(row);
        p.detailsItem.insert_child_at_index(p.detailsItem._windows, 2);
        // The item's spacer expands like the window rows and takes a share of the spare width, so
        // meters would end at different x per provider.
        p.detailsItem.get_children().find((child) => child.has_style_class_name("popup-menu-item-expander")).x_expand =
          false;
        p.header.add_style_class_name("quota-popup-provider-header");
        this.menu.addMenuItem(p.header);
        this.menu.addMenuItem(p.statusRow);
        if (p.detailsItem._windowsFirst) this.menu.addMenuItem(p.detailsItem);
        for (const section of p.readingSections) {
          if (section.header) {
            section.header.label.add_style_class_name("quota-popup-header");
            section.header.label.clutter_text.line_wrap = true;
            this.menu.addMenuItem(section.header);
          }
          this.menu.addMenuItem(section.balanceRow);
          this.menu.addMenuItem(section.grantRow);
        }
        this.menu.addMenuItem(p.resetRow);
        this.menu.addMenuItem(p.resetDetailsItem);
        this.menu.addMenuItem(p.burnRow);
        this.menu.addMenuItem(p.spendRow);
        if (!p.detailsItem._windowsFirst) this.menu.addMenuItem(p.detailsItem);
        p.header.label.add_style_class_name("quota-popup-header");
        p.header.label.clutter_text.line_wrap = true;
      }
    }

    _makeDetailsSubmenu(title) {
      const item = new PopupMenu.PopupSubMenuMenuItem(title);
      item._detailRows = [];
      return item;
    }

    _renderDetails(item, details) {
      if (!item) return;
      const next = details.filter((detail) => typeof detail === "string" && detail.length > 0);
      if (item._detailRows.map((row) => row.label.get_text()).join("\n") === next.join("\n")) {
        item.visible = next.length > 0;
        return;
      }
      item.menu.removeAll();
      item._detailRows = next.map((detail) => {
        const row = new PopupMenu.PopupMenuItem(detail, { reactive: false, can_focus: false });
        row.add_style_class_name("quota-popup-read-only");
        row.label.clutter_text.line_wrap = true;
        row.label.clutter_text.line_wrap_mode = Pango.WrapMode.WORD_CHAR;
        row.label.clutter_text.ellipsize = 0;
        item.menu.addMenuItem(row);
        return row;
      });
      item.visible = next.length > 0;
    }

    _makeTextRow() {
      const item = new PopupMenu.PopupBaseMenuItem({ reactive: false, can_focus: false });
      item.add_style_class_name("quota-popup-read-only");
      item.add_style_class_name("quota-popup-bar-item");
      item._summaryLabel = new St.Label({ text: "", style_class: "quota-popup-row", x_expand: true });
      item._summaryLabel.clutter_text.line_wrap = true;
      item._summaryLabel.clutter_text.line_wrap_mode = Pango.WrapMode.WORD_CHAR;
      item._summaryLabel.clutter_text.ellipsize = 0;
      item.add_child(item._summaryLabel);
      return item;
    }

    _makeGrantRow() {
      const item = new PopupMenu.PopupBaseMenuItem({ reactive: false, can_focus: false });
      item.add_style_class_name("quota-popup-read-only");
      item.add_style_class_name("quota-popup-bar-item");
      item._box = new St.BoxLayout({ orientation: Clutter.Orientation.VERTICAL, x_expand: true });
      item._grantRows = [];
      item._lines = [];
      item.add_child(item._box);
      return item;
    }

    _makeQuotaRow(label) {
      const item = new St.BoxLayout({
        style_class: "quota-popup-bar-content quota-popup-bar-item",
        orientation: Clutter.Orientation.VERTICAL,
        x_expand: true,
      });
      item._summaryLabel = new St.Label({
        text: `${label}:`,
        style_class: "quota-popup-row",
        x_expand: false,
      });
      item._summaryLabel.clutter_text.line_wrap = true;
      item._summaryLabel.clutter_text.line_wrap_mode = Pango.WrapMode.WORD_CHAR;
      item._summaryLabel.clutter_text.ellipsize = 0;
      item._usageLabel = new St.Label({ text: "no data", style_class: "quota-popup-row" });
      item._resetLabel = new St.Label({ text: "", style_class: "quota-popup-row quota-popup-timing" });
      item._forecastLabel = new St.Label({
        text: "",
        style_class: "quota-popup-row quota-popup-timing",
        x_expand: true,
      });
      for (const label of [item._resetLabel, item._forecastLabel]) {
        label.clutter_text.line_wrap = true;
        label.clutter_text.line_wrap_mode = Pango.WrapMode.WORD_CHAR;
        label.clutter_text.ellipsize = 0;
      }
      item._heading = new St.BoxLayout({ style_class: "quota-popup-window-heading", x_expand: true });
      item._heading.add_child(item._summaryLabel);
      item._heading.add_child(item._usageLabel);
      item._heading.add_child(item._resetLabel);
      item._heading.add_child(item._forecastLabel);
      item._bars = new St.BoxLayout({
        style_class: "quota-bar-container",
        orientation: Clutter.Orientation.VERTICAL,
        x_expand: true,
      });

      item._quotaBar = this._makeQuotaBar();

      item._bars.add_child(item._quotaBar.track);
      item.add_child(item._heading);
      item.add_child(item._bars);
      return item;
    }

    // Match the web board's two-marker meter: the colored fill is quota used,
    // the tick is time elapsed, and the shaded gap makes the pace deviation
    // visible without needing a second bar.
    _makeQuotaBar() {
      const track = new St.Widget({
        style_class: "quota-bar-track",
        x_expand: true,
        accessible_role: Atk.Role.LEVEL_BAR,
      });
      const fill = new St.Widget({ style_class: "quota-bar-fill" });
      const deviation = new St.Widget({ style_class: "quota-bar-deviation" });
      const tick = new St.Widget({ style_class: "quota-bar-tick" });
      const bar = { track, fill, deviation, tick, usageFraction: null, elapsedFraction: null, accessibleUsage: 0 };
      const accessible = St.GenericAccessible.new_for_actor(track);
      track.set_accessible(accessible);
      accessible.connect("get-current-value", () => bar.accessibleUsage);
      accessible.connect("get-minimum-value", () => 0);
      accessible.connect("get-maximum-value", () => 100);

      track.add_child(fill);
      track.add_child(deviation);
      track.add_child(tick);
      track.connect("notify::allocation", () => this._applyQuotaBar(bar));
      this._applyQuotaBar(bar);
      return bar;
    }

    _applyQuotaBar(bar) {
      const box = bar.track.get_allocation_box();
      const trackWidth = box.x2 - box.x1;
      const trackHeight = box.y2 - box.y1;
      if (!(trackWidth > 0) || !(trackHeight > 0)) return;

      const usage = bar.usageFraction;
      const elapsed = bar.elapsedFraction;
      const usageWidth = usage == null ? 0 : Math.round(trackWidth * usage);
      const elapsedPosition = elapsed == null ? null : Math.round(trackWidth * elapsed);

      bar.fill.visible = usage != null;
      bar.fill.remove_style_class_name("quota-bar-fill-end");
      if (usage != null && usage >= 1) bar.fill.add_style_class_name("quota-bar-fill-end");
      bar.fill.set_position(0, 0);
      bar.fill.set_size(usageWidth, trackHeight);

      const hasDeviation = elapsedPosition != null && usage != null && usageWidth !== elapsedPosition;
      bar.deviation.visible = hasDeviation;
      if (hasDeviation) {
        const deviationStart = Math.min(usageWidth, elapsedPosition);
        bar.deviation.set_position(deviationStart, 0);
        bar.deviation.set_size(Math.abs(usageWidth - elapsedPosition), trackHeight);
        bar.deviation.remove_style_class_name("quota-bar-ahead");
        bar.deviation.remove_style_class_name("quota-bar-behind");
        bar.deviation.add_style_class_name(usageWidth > elapsedPosition ? "quota-bar-ahead" : "quota-bar-behind");
      }

      bar.tick.visible = elapsedPosition != null;
      if (elapsedPosition != null) {
        bar.tick.set_position(Math.max(0, Math.min(trackWidth - 2, elapsedPosition - 1)), 0);
        bar.tick.set_size(2, trackHeight);
      }
    }

    _setQuotaBar(bar, usageFraction, elapsedFractionValue, tint) {
      bar.usageFraction = clamp01(usageFraction);
      bar.elapsedFraction = clamp01(elapsedFractionValue);
      this._setBarTint(bar, tint);
      this._applyQuotaBar(bar);
    }

    _setBarTint(bar, tint) {
      for (const cls of TINT_CLASSES) bar.fill.remove_style_class_name(cls);
      bar.fill.add_style_class_name(`quota-${tint}`);
    }

    _mapWindow(w) {
      if (!w) return null;
      const resetAtMs = w.reset_at ? new Date(w.reset_at).getTime() : null;
      return {
        name: w.name ?? null,
        usedPercent: w.used_percent ?? null,
        resetAtMs,
        resetSeconds: w.reset_seconds ?? null,
        label: w.label,
        used: w.used,
        reset: w.reset,
        pace: w.pace,
        forecast: w.forecast,
        exhaustionDuration: w.exhaustion_duration ?? null,
        tint: w.tint,
        elapsed: w.elapsed,
        exhausted: w.exhausted,
        resetPending: w.reset_pending === true,
      };
    }

    _mapExtraSpend(extra) {
      if (!extra) return null;
      return { used_usd: extra.used_usd, monthly_limit_usd: extra.monthly_limit_usd };
    }

    _loadViewData(data) {
      const entries = (Array.isArray(data.providers) ? data.providers : []).filter((provider) =>
        PROVIDER_DEFS.some((definition) => definition.id === provider?.provider)
      );
      this._setProviderVisibility(entries);
      const fetchedAt = data.fetched_at ? new Date(data.fetched_at).getTime() : null;
      this._viewConnectionError = data.connection_error ?? null;
      for (const p of this._providers) {
        const pq = entries.find((x) => x.provider === p.providerId && (x.account_id ?? null) === p.accountId);
        if (!pq) {
          p.state = emptyProviderState();
          continue;
        }
        const selected = pq.display;
        const result = selected.result;
        p.state = {
          label: pq.label || p.label,
          balances: pq.balances ?? [],
          grants: pq.grants ?? [],
          windows: (pq.display_windows ?? []).map((window) => this._mapWindow(window)),
          observedAtMs: selected.observed_at ? new Date(selected.observed_at).getTime() : null,
          staleSince: pq.stale_since ? new Date(pq.stale_since).getTime() : null,
          staleAtMs: pq.stale_at ? new Date(pq.stale_at).getTime() : null,
          errorSummary: pq.error_summary ?? null,
          errorDetail: pq.error_detail ?? null,
          extraSpend: this._mapExtraSpend(result?.extra_spend),
          monthlyExtraSpend: pq.monthly_extra_spend ?? null,
          availableResetCredits: result?.available_reset_credits ?? null,
          availableResetCreditExpiries: result?.available_reset_credit_expiries ?? [],
          resetCreditExpiryLookupFailed: result?.reset_credit_expiry_lookup_failed === true,
          currentlyOverPlan: pq.currently_over_plan === true,
          paidCreditsActive: pq.paid_credits_active === true,
          burn: pq.burn ?? null,
          summaryTint: pq.summary_tint ?? "unknown",
          summaryIndex: pq.summary_index ?? null,
        };
      }
      const needsRebuild = this._providers.some((p) => {
        const groups = readingGroups(p.state);
        return (
          p.windowRows.length !== Math.max(1, p.state.windows.length) ||
          p.detailsItem._windowsFirst !== p.state.windows.length > 0 ||
          p.readingSections.length !== groups.length ||
          p.readingSections.some((section, index) => section.name !== groups[index].name)
        );
      });
      if (needsRebuild) this._buildPopup();
    }

    _setProviderVisibility(entries) {
      const currentIds = this._providers.map(({ id }) => id);
      const definitions = PROVIDER_DEFS.flatMap((def) =>
        entries
          .filter((entry) => entry.provider === def.id)
          .map((entry) => ({
            ...def,
            providerId: def.id,
            accountId: entry.account_id ?? null,
            id: entry.account_id ? `${def.id}:${entry.account_id}` : def.id,
          }))
      );
      const nextIds = definitions.map(({ id }) => id);
      if (currentIds.length === nextIds.length && currentIds.every((id, index) => id === nextIds[index])) return;

      const priorState = new Map(this._providers.map((provider) => [provider.id, provider.state]));
      this._providers = definitions.map((def) => ({
        ...def,
        state: priorState.get(def.id) ?? emptyProviderState(),
        icon: null,
        paceLabel: null,
        header: null,
        windowRows: [],
      }));

      if (this._panelBox) {
        this.remove_child(this._panelBox);
        this._panelBox.destroy();
      }
      this._buildPanel();
      this._buildPopup();
    }

    _setTint(icon, paceLabel, tint) {
      if (icon) {
        for (const cls of TINT_CLASSES) icon.remove_style_class_name(cls);
        icon.add_style_class_name(`quota-${tint}`);
      }
      for (const cls of TINT_CLASSES) paceLabel.remove_style_class_name(cls);
      paceLabel.add_style_class_name(`quota-${tint}`);
    }

    _renderPanel() {
      const subscriptions = this._providers.filter(({ id }) => !isApiProvider(id));
      this._emptyLabel.visible = subscriptions.length === 0;
      for (const def of PROVIDER_DEFS) {
        const accounts = subscriptions.filter((provider) => provider.providerId === def.id);
        for (const p of accounts) {
          this._renderProvider(p.state, accounts.length === 1 ? p.icon : null, p.paceLabel);
        }
      }
    }

    _renderProvider(state, icon, paceLabel) {
      if (!paceLabel) return;
      const { windows, staleAge } = effectiveState(state);
      const current = hasCurrentData(this._streamStatus, this._sourceHealth, this._freshness);
      if (state.errorSummary && windows.length === 0) {
        this._setTint(icon, paceLabel, current ? "error" : "stale");
        paceLabel.set_text("!");
        return;
      }
      if (windows.length === 0) {
        this._setTint(icon, paceLabel, "unknown");
        paceLabel.set_text("");
        return;
      }
      const liveWindows = windows.map((window) => withLiveReset(window));
      const exhaustedWindows = liveWindows.filter((window) => window.exhausted);
      const stale = staleAge != null;
      const {
        resetPending,
        overPlan,
        paidCredits: paidCreditsActive,
      } = quotaActivity(liveWindows, stale, state.currentlyOverPlan, state.paidCreditsActive);
      const tint =
        !current || resetPending || stale ? "stale" : overPlan || paidCreditsActive ? "hot" : state.summaryTint;
      this._setTint(icon, paceLabel, tint);
      const fullPace = state.summaryIndex == null ? "" : (liveWindows[state.summaryIndex]?.pace ?? "");
      const paceText = this._settings.get_boolean("panel-show-pace-unit") ? fullPace : fullPace.replace(/ pp$/, "");
      const burning = state.burn?.in_peak === true ? "🔥" : "";
      if (resetPending) {
        paceLabel.set_text(`↻?${stale ? " ~" : ""}${burning}`);
      } else if (stale) {
        paceLabel.set_text(`~${burning}`);
      } else if (paidCreditsActive) {
        paceLabel.set_text(`⚡${paceText}${burning}`);
      } else if (overPlan) {
        paceLabel.set_text(`${formatCompactDollars(state.extraSpend.used_usd)} ⚡${burning}`);
      } else if (exhaustedWindows.length > 0) {
        const resetSeconds = Math.max(...exhaustedWindows.map((window) => window.resetSeconds));
        paceLabel.set_text(`↻${formatDuration(resetSeconds)}${burning}`);
      } else {
        paceLabel.set_text(burning ? `${paceText}${burning}`.trim() : paceText);
      }
    }

    _renderPopup() {
      this._renderStreamStatus();
      for (const p of this._providers) {
        const groups = readingGroups(p.state);
        const single = groups.length === 1;
        const inlineBalance =
          !isApiProvider(p.id) || (single && !groups[0].name && p.providerId !== "anthropic_platform");
        this._renderProviderHeader(
          p.header,
          p.state.label || p.label,
          single ? groups[0] : null,
          single,
          inlineBalance
        );
        p.readingSections.forEach((section, index) => {
          const group = groups[index];
          if (section.header)
            this._renderProviderHeader(section.header, group.name, group, false, !isApiProvider(p.id));
          this._renderBalanceRow(section.balanceRow, group, inlineBalance && (single || section.header !== null));
          this._renderGrantRow(section.grantRow, group);
        });
        this._renderResetRow(p.resetRow, p.resetDetailsItem, p.state);
        this._renderStatusRow(p.statusRow, p.state);
        this._renderBurnRow(p.burnRow, p.state);
        this._renderSpendRow(p.spendRow, p.state);
        const { windows, staleAge } = effectiveState(p.state);
        windows.forEach((window, index) => this._renderPopupRow(p.windowRows[index], window, staleAge));
        p.windowRows.forEach((row, index) => (row.visible = index < windows.length));
        p.detailsItem._windows.visible = windows.length > 0;
        p.detailsItem.label.visible = windows.length === 0;
        p.detailsItem.label_actor = windows.length ? null : p.detailsItem.label;
        p.detailsItem.accessible_name = windows.length
          ? `Quota details: ${p.windowRows
              .filter((row) => row.visible)
              .map((row) => quotaRowText(row))
              .join("; ")}`
          : "Details";
        this._renderProviderDetails(p.detailsItem, p.state);
      }
      const rows = this._providers.flatMap((p) => p.windowRows.filter((row) => row.visible));
      this._alignColumns(rows, [
        ["_summaryLabel", 100],
        ["_usageLabel", 55],
        ["_resetLabel", 90],
      ]);
      const grants = this._providers.flatMap((p) =>
        p.readingSections.flatMap((section) => section.grantRow._grantRows)
      );
      this._alignColumns(grants, [
        ["_name", 110],
        ["_amount", 80],
      ]);
    }

    _alignColumns(rows, columns) {
      // Bound labels so long names wrap without squeezing the following fields off-screen.
      for (const [key, maxWidth] of columns) {
        const width = Math.min(
          maxWidth,
          Math.ceil(Math.max(0, ...rows.map((row) => row[key].clutter_text.get_preferred_width(-1)[1])))
        );
        for (const row of rows) {
          if (row[key]._columnWidth !== width) {
            row[key]._columnWidth = width;
            row[key].set_width(width);
          }
        }
      }
    }

    _renderProviderHeader(item, title, group, includeGroup, inlineBalance) {
      const parts = [title];
      if (includeGroup && group?.name) parts.push(group.name);
      const balance = group && headerBalance(group);
      if (balance && inlineBalance) parts.push(`${balance.label ? `${balance.label}: ` : ""}${balance.value}`);
      item.label.set_text(parts.join(" · "));
    }

    _renderBalanceRow(item, group, hasHeader) {
      const lines = group.balances.map((balance) => {
        const staleSince = balanceStaleSince(balance);
        const stale = staleSince == null ? "" : ` · stale ${formatAge(Math.max(0, (nowMs() - staleSince) / 1000))} ago`;
        return `${balance.label ? `${balance.label}: ` : ""}${balance.value}${stale}`;
      });
      item.visible = lines.length > 0 && (!hasHeader || headerBalance(group) === null);
      item._summaryLabel.set_text(lines.join("\n"));
    }

    _renderGrantRow(item, group) {
      item._lines = group.grants.map((grant) => formatGrant(grant));
      item.visible = item._lines.length > 0;
      item.accessible_name = item._lines.join("; ");
      while (item._grantRows.length > group.grants.length) item._grantRows.pop().box.destroy();
      while (item._grantRows.length < group.grants.length) {
        const box = new St.BoxLayout({ style_class: "quota-popup-grant-columns", x_expand: true });
        const labels = [0, 1, 2].map((index) => {
          const label = new St.Label({ style_class: "quota-popup-row quota-popup-secondary", x_expand: index === 2 });
          label.clutter_text.line_wrap = true;
          label.clutter_text.line_wrap_mode = Pango.WrapMode.WORD_CHAR;
          label.clutter_text.ellipsize = 0;
          box.add_child(label);
          return label;
        });
        item._box.add_child(box);
        item._grantRows.push({ box, _name: labels[0], _amount: labels[1], _context: labels[2] });
      }
      group.grants.forEach((grant, index) => {
        const row = item._grantRows[index];
        row._name.set_text(`${grant.label}:`);
        row._amount.set_text(`${grant.remaining} left`);
        const context = [formatExpiry(grant.expires_at)];
        if (grant.scope) context.push(`scope: ${grant.scope}`);
        if (grant.status) context.push(grant.status);
        row._context.set_text(context.join(" · "));
      });
    }

    _renderResetRow(item, detailItem, state) {
      const count = state.availableResetCredits;
      const summary = showResetCredits(
        count,
        state.windows.map((window) => withLiveReset(window))
      )
        ? formatBankedResets(
            count,
            state.availableResetCreditExpiries,
            state.resetCreditExpiryLookupFailed,
            new Date(nowMs())
          )
        : null;
      const label = summary == null ? "" : `Banked resets: ${summary}`;
      const knownExpiries =
        count > 0 ? formatKnownResetExpiries(state.availableResetCreditExpiries, new Date(nowMs())) : null;
      const details = knownExpiries ? [knownExpiries] : [];
      detailItem.label.set_text(label);
      this._renderDetails(detailItem, details);
      detailItem.visible = summary != null && details.length > 0;
      item.visible = summary != null && details.length === 0;
      item._summaryLabel.set_text(item.visible ? label : "");
    }

    _renderStatusRow(item, state) {
      const { staleAge } = effectiveState(state);
      const hasData =
        state.windows.length > 0 ||
        state.balances.length > 0 ||
        state.grants.length > 0 ||
        state.monthlyExtraSpend != null;
      const parts = [];
      const { resetPending, status } = quotaActivity(
        state.windows.map((window) => withLiveReset(window)),
        staleAge != null,
        state.currentlyOverPlan,
        state.paidCreditsActive,
        state.monthlyExtraSpend != null
      );
      if (status) parts.push(status);
      if (state.errorSummary) parts.push(state.errorSummary);
      if (staleAge != null) parts.push(`Stale · observation ${formatAge(staleAge)} old`);
      if (!hasData) parts.push("No quota or balance readings");
      item.visible = parts.length > 0;
      item._summaryLabel.set_text(parts.join(" · "));
      item._summaryLabel.remove_style_class_name("quota-popup-status-warning");
      item._summaryLabel.remove_style_class_name("quota-popup-status-urgent");
      if (state.errorSummary || (status && staleAge == null && !resetPending))
        item._summaryLabel.add_style_class_name("quota-popup-status-urgent");
      else if (staleAge != null || resetPending) item._summaryLabel.add_style_class_name("quota-popup-status-warning");
    }

    _renderSpendRow(item, state) {
      const { windows, staleAge } = effectiveState(state);
      const { overPlan } = quotaActivity(
        windows.map((window) => withLiveReset(window)),
        staleAge != null,
        state.currentlyOverPlan,
        state.paidCreditsActive,
        state.monthlyExtraSpend != null
      );
      const spend = formatExtraSpend(state.monthlyExtraSpend);
      item.visible = spend != null;
      item._summaryLabel.clutter_text.set_markup(
        `${escapeMarkup(spend ?? "")}${overPlan ? ' · <span foreground="#ffffff" weight="bold">extra usage enabled</span>' : ""}`
      );
    }

    _renderBurnRow(item, state) {
      const hasSubstantiveData = state.windows.length > 0 || state.balances.length > 0 || state.grants.length > 0;
      const summary = hasSubstantiveData && state.burn ? formatBurnSummary(state.burn) : null;
      item.visible = summary != null;
      item._summaryLabel.set_text(summary ?? "");
    }

    _renderProviderDetails(item, state) {
      const details = [];
      if (state.errorDetail) details.push(`${state.errorSummary ?? "Refresh failed"}: ${state.errorDetail}`);
      const includeGroup = readingGroups(state).length > 1;
      for (const balance of state.balances) {
        if (balance.pool_detail)
          details.push(
            `${includeGroup && balance.group ? `${balance.group} · ` : ""}${balance.label}: ${balance.pool_detail}`
          );
        if (balance.exact_value)
          details.push(
            `${includeGroup && balance.group ? `${balance.group} · ` : ""}${balance.label}: exact ${balance.exact_value}`
          );
        if (balance.error)
          details.push(
            `${includeGroup && balance.group ? `${balance.group} · ` : ""}${balance.label}: ${balance.error}`
          );
      }
      details.push(...state.grants.map((grant) => formatGrant(grant, true, includeGroup)).filter(Boolean));
      if (state.monthlyExtraSpend) {
        const { used_usd: used, monthly_limit_usd: limit } = state.monthlyExtraSpend;
        const exact = formatExtraSpendExact(used, limit);
        if (extraSpendHasHiddenFraction(used, limit)) details.push(`Exact extra spend: ${exact}`);
      }
      const { staleAge } = effectiveState(state);
      for (const window of state.windows.map((window) => withLiveReset(window))) {
        if (staleAge == null && window.pace) details.push(`${window.label} pace: ${window.pace}`);
      }
      if (state.windows.length) {
        details.push("Forecasts use average usage since the window started.");
        details.push("Meter fill is quota used; tick is time elapsed.");
      }
      // A known zero is hidden by default unless a window is exhausted. Keep it
      // available in quota details only when the separate reset row is hidden.
      if (
        state.availableResetCredits === 0 &&
        !showResetCredits(
          state.availableResetCredits,
          state.windows.map((window) => withLiveReset(window))
        )
      )
        details.push("Banked resets: 0");
      const schedule = formatPeakSchedule(state.burn);
      if (schedule && (state.windows.length || state.balances.length || state.grants.length)) details.push(schedule);
      this._renderDetails(item, details);
    }

    _renderPopupRow(item, state, staleAgeSeconds) {
      item._bars.visible = true;
      const liveState = withLiveReset(state, staleAgeSeconds != null);
      item._summaryLabel.set_text(`${state.label}:`);
      item._usageLabel.clutter_text.set_markup(`<b>${escapeMarkup(liveState.used)}%</b>`);
      const reset =
        liveState.reset === "awaiting update"
          ? liveState.reset
          : `↻ ${this._settings.get_boolean("popup-show-reset-in") ? "in " : ""}${liveState.reset}`;
      item._resetLabel.set_text(reset);
      let forecast = staleAgeSeconds == null ? (liveState.forecast ?? "") : "";
      if (forecast && liveState.exhaustionDuration && this._settings.get_boolean("popup-use-exhaustion-icon"))
        forecast = `📉 ~${liveState.exhaustionDuration}`;
      item._forecastLabel.set_text(forecast);
      if (forecast && liveState.exhausted && !liveState.resetPending)
        item._forecastLabel.add_style_class_name("quota-popup-exhausted");
      else item._forecastLabel.remove_style_class_name("quota-popup-exhausted");
      const bar = item._quotaBar;
      bar.track.accessible_name = `${state.label} quota usage`;
      const accessible = bar.track.get_accessible();
      accessible.set_description(
        `${state.used}% used, ${roundHalfToEven(state.elapsed * 100)}% of the window elapsed. Fill is quota used; tick is time elapsed.`
      );
      const accessibleUsage = Math.max(0, Math.min(100, state.used));
      if (bar.accessibleUsage !== accessibleUsage) {
        bar.accessibleUsage = accessibleUsage;
        accessible.notify("accessible-value");
      }
      this._setQuotaBar(
        item._quotaBar,
        state.usedPercent == null ? null : state.usedPercent / 100,
        state.elapsed,
        staleAgeSeconds != null || liveState.resetPending ? "stale" : state.tint
      );
    }

    _startDisplayTick() {
      if (this._displayTickId) return;
      this._displayTickId = GLib.timeout_add_seconds(GLib.PRIORITY_DEFAULT, 1, () => {
        if (this._destroyed) {
          this._displayTickId = null;
          return GLib.SOURCE_REMOVE;
        }
        this._renderPanel();
        if (this.menu.isOpen) this._renderPopup();
        return GLib.SOURCE_CONTINUE;
      });
    }

    _stopDisplayTick() {
      if (!this._displayTickId) return;
      GLib.source_remove(this._displayTickId);
      this._displayTickId = null;
    }

    destroy() {
      this._destroyed = true;
      if (this._fixtureMode) fixtureNowMs = null;
      this._daemon.destroy();
      this._unexportTestInterface?.();
      this._unexportTestInterface = null;
      this._settings.disconnect(this._settingsChangedId);
      this._stopDisplayTick();
      if (this._menuOpenId) {
        this.menu.disconnect(this._menuOpenId);
        this._menuOpenId = null;
      }
      super.destroy();
    }
  }
);
