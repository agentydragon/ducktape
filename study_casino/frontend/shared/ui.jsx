import { COLORS } from "./theme.js";

/** Red inline error banner. Shared by the admin-capable views. */
export function ErrorBanner({ children }) {
  return (
    <div
      style={{
        background: "rgba(180,40,40,0.25)",
        border: `1px solid ${COLORS.red}`,
        padding: "10px 14px",
        marginBottom: 16,
        color: COLORS.cream,
        fontSize: 13,
      }}
    >
      {children}
    </div>
  );
}

/** Admin free-text user picker panel ("Viewing … for <input> Reload").
 *  Shared by StatsView and CasinoStatsView; an empty value means "yourself". */
export function AdminUserPicker({ label, value, onChange, onReload }) {
  return (
    <div
      className="panel"
      style={{ padding: 12, marginBottom: 18, display: "flex", gap: 10, alignItems: "center", flexWrap: "wrap" }}
    >
      <span style={{ color: COLORS.creamDim, fontSize: 12, letterSpacing: "0.1em", textTransform: "uppercase" }}>
        {label}
      </span>
      <input
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder="(yourself)"
        style={{ minWidth: 200 }}
      />
      <button className="btn" onClick={onReload}>
        Reload
      </button>
    </div>
  );
}

export function WagerInput({ credits, value, onChange, disabled, style }) {
  return (
    <input
      type="number"
      value={value}
      onChange={(e) => onChange(Math.max(1, Math.min(credits, parseInt(e.target.value) || 0)))}
      disabled={disabled}
      min="1"
      max={credits}
      style={style}
    />
  );
}

export function WagerPresets({ credits, onChange, disabled, amounts = [5, 10, 25, 50, 100], style, children }) {
  return (
    <div style={{ display: "flex", gap: 4, flexWrap: "wrap", ...style }}>
      {amounts.map((amount) => {
        const unavailable = disabled || credits < amount;
        return (
          <button
            key={amount}
            onClick={() => onChange(Math.min(amount, credits))}
            disabled={unavailable}
            style={{
              padding: "4px 10px",
              fontSize: 11,
              background: "transparent",
              color: COLORS.creamDim,
              border: "1px solid rgba(212,165,72,0.3)",
              cursor: unavailable ? "not-allowed" : "pointer",
              opacity: unavailable ? 0.4 : 1,
            }}
          >
            {amount}
          </button>
        );
      })}
      {children}
    </div>
  );
}

export function SectionTitle({ children, small }) {
  return (
    <div
      className="display-font"
      style={{
        fontSize: small ? 14 : 16,
        color: COLORS.gold,
        letterSpacing: "0.3em",
        textTransform: "uppercase",
        marginBottom: 14,
        fontWeight: 600,
        paddingBottom: 6,
        borderBottom: `1px solid rgba(212,165,72,0.2)`,
      }}
    >
      {children}
    </div>
  );
}

/** Small uppercase caption above a form field. */
export function FieldLabel({ children }) {
  return (
    <div
      style={{
        fontSize: 10,
        color: COLORS.creamDim,
        letterSpacing: "0.2em",
        textTransform: "uppercase",
        marginBottom: 4,
      }}
    >
      {children}
    </div>
  );
}

export function StatCard({ label, value, accent }) {
  return (
    <div
      className="deco-corners"
      style={{
        padding: "16px 20px",
        background: "rgba(0,0,0,0.3)",
        border: `1px solid ${accent ? COLORS.gold : "rgba(212,165,72,0.25)"}`,
      }}
    >
      <div
        style={{
          fontSize: 11,
          color: COLORS.creamDim,
          letterSpacing: "0.2em",
          textTransform: "uppercase",
          marginBottom: 6,
        }}
      >
        {label}
      </div>
      <div
        className="display-font mono"
        style={{
          fontSize: 24,
          fontWeight: 700,
          color: accent ? COLORS.gold : COLORS.cream,
        }}
      >
        {value}
      </div>
    </div>
  );
}
