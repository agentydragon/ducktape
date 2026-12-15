import { useState } from "react";
import { fmtDateTime, fmtHoursMin } from "./format.js";
import { COLORS, SUBJECTS } from "./theme.js";
import { FieldLabel } from "./ui.jsx";

// Returns a "YYYY-MM-DDTHH:MM" string in the user's local timezone, suitable
// for the value of an <input type="datetime-local">. The native Date.toISO
// methods return UTC, which would shift the picker by the browser's offset.
export function localDatetimeInputValue(date) {
  const pad = (n) => String(n).padStart(2, "0");
  return (
    `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}` +
    `T${pad(date.getHours())}:${pad(date.getMinutes())}`
  );
}

export function AddPastSessionForm({ offline, onAdd }) {
  const [subject, setSubject] = useState(SUBJECTS[0]);
  const [hours, setHours] = useState(0);
  const [minutes, setMinutes] = useState(30);
  const [endedAt, setEndedAt] = useState(() => localDatetimeInputValue(new Date()));

  const seconds = Math.max(0, parseInt(hours) || 0) * 3600 + Math.max(0, Math.min(59, parseInt(minutes) || 0)) * 60;
  // Browsers parse "YYYY-MM-DDTHH:MM" as local time, which is what the picker
  // shows the user — no manual TZ adjustment needed.
  const endedAtMs = new Date(endedAt).getTime();
  const canAdd = !offline && subject && seconds > 0 && Number.isFinite(endedAtMs);

  const handleAdd = () => {
    if (!canAdd) return;
    onAdd(subject, seconds, endedAtMs);
    setHours(0);
    setMinutes(30);
    setEndedAt(localDatetimeInputValue(new Date()));
  };

  const minutesEarned = Math.floor(seconds / 60);

  return (
    <div className="panel" style={{ padding: 18, marginBottom: 32 }}>
      <div
        style={{
          display: "grid",
          gridTemplateColumns: "minmax(140px, 1.4fr) minmax(180px, 1fr) minmax(200px, 1.2fr) auto",
          gap: 10,
          alignItems: "end",
        }}
      >
        <div>
          <FieldLabel>Subject</FieldLabel>
          <select value={subject} onChange={(e) => setSubject(e.target.value)} style={{ width: "100%" }}>
            {SUBJECTS.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
        </div>
        <div>
          <FieldLabel>Duration</FieldLabel>
          <div style={{ display: "flex", gap: 4, alignItems: "center" }}>
            <input
              type="number"
              value={hours}
              onChange={(e) => setHours(e.target.value)}
              min="0"
              style={{ width: 64 }}
            />
            <span style={{ fontSize: 12, color: COLORS.creamDim }}>h</span>
            <input
              type="number"
              value={minutes}
              onChange={(e) => setMinutes(e.target.value)}
              min="0"
              max="59"
              style={{ width: 64 }}
            />
            <span style={{ fontSize: 12, color: COLORS.creamDim }}>m</span>
          </div>
        </div>
        <div>
          <FieldLabel>Ended at</FieldLabel>
          <input
            type="datetime-local"
            value={endedAt}
            onChange={(e) => setEndedAt(e.target.value)}
            style={{ width: "100%" }}
          />
        </div>
        <button className="btn btn-primary" onClick={handleAdd} disabled={!canAdd}>
          Add session
        </button>
      </div>
      <div style={{ fontSize: 11, color: COLORS.creamDim, marginTop: 10 }}>
        {canAdd ? (
          <>
            Will log {fmtHoursMin(seconds)} of {subject} ending{" "}
            {new Date(endedAtMs).toLocaleString([], {
              month: "short",
              day: "numeric",
              hour: "numeric",
              minute: "2-digit",
            })}
            . Earns <strong style={{ color: COLORS.gold }}>+{minutesEarned} credits</strong>.
          </>
        ) : (
          "Pick a subject, duration, and end time."
        )}
      </div>
    </div>
  );
}

export function SessionRow({ session, isLast, offline, onEdit, onDelete }) {
  const [editing, setEditing] = useState(false);
  const [confirmDel, setConfirmDel] = useState(false);
  const [subject, setSubject] = useState(session.subject);
  const [hours, setHours] = useState(Math.floor(session.seconds / 3600));
  const [minutes, setMinutes] = useState(Math.floor((session.seconds % 3600) / 60));

  const startEdit = () => {
    setSubject(session.subject);
    setHours(Math.floor(session.seconds / 3600));
    setMinutes(Math.floor((session.seconds % 3600) / 60));
    setEditing(true);
    setConfirmDel(false);
  };

  const saveEdit = () => {
    const h = Math.max(0, parseInt(hours) || 0);
    const m = Math.max(0, Math.min(59, parseInt(minutes) || 0));
    const newSeconds = h * 3600 + m * 60;
    onEdit(session.id, { subject, seconds: newSeconds });
    setEditing(false);
  };

  const handleDelete = () => {
    if (confirmDel) {
      onDelete(session.id);
    } else {
      setConfirmDel(true);
      setTimeout(() => setConfirmDel(false), 3000);
    }
  };

  const baseStyle = {
    padding: "10px 18px",
    borderBottom: isLast ? "none" : `1px solid rgba(212,165,72,0.08)`,
    fontSize: 13,
  };

  if (editing) {
    return (
      <div style={{ ...baseStyle, background: "rgba(212,165,72,0.05)" }}>
        <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
          <select
            value={subject}
            onChange={(e) => setSubject(e.target.value)}
            style={{ flex: "1 1 140px", minWidth: 120 }}
          >
            {SUBJECTS.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
          <div style={{ display: "flex", gap: 4, alignItems: "center" }}>
            <input
              type="number"
              value={hours}
              onChange={(e) => setHours(e.target.value)}
              min="0"
              style={{ width: 56 }}
            />
            <span style={{ fontSize: 12, color: COLORS.creamDim }}>h</span>
            <input
              type="number"
              value={minutes}
              onChange={(e) => setMinutes(e.target.value)}
              min="0"
              max="59"
              style={{ width: 56 }}
            />
            <span style={{ fontSize: 12, color: COLORS.creamDim }}>m</span>
          </div>
          <div style={{ display: "flex", gap: 4 }}>
            <button
              className="btn btn-primary"
              style={{ padding: "6px 12px", fontSize: 11 }}
              onClick={saveEdit}
              disabled={offline}
            >
              Save
            </button>
            <button className="btn" style={{ padding: "6px 12px", fontSize: 11 }} onClick={() => setEditing(false)}>
              Cancel
            </button>
          </div>
        </div>
        <div style={{ fontSize: 11, color: COLORS.creamDim, marginTop: 6 }}>
          Current: {fmtHoursMin(session.seconds)} ({Math.floor(session.seconds / 60)} cr). Changing duration will adjust
          your credit balance by the difference.
        </div>
      </div>
    );
  }

  return (
    <div
      style={{
        ...baseStyle,
        display: "flex",
        justifyContent: "space-between",
        alignItems: "center",
        gap: 12,
      }}
    >
      <div style={{ minWidth: 0, flex: 1 }}>
        <span style={{ color: COLORS.cream }}>{session.subject}</span>
        <span style={{ color: COLORS.creamDim, marginLeft: 12, fontSize: 12 }}>{fmtDateTime(session.endedAt)}</span>
      </div>
      <div style={{ display: "flex", gap: 12, alignItems: "center" }}>
        <span className="mono" style={{ color: COLORS.cream }}>
          {fmtHoursMin(session.seconds)}
        </span>
        <span className="mono" style={{ color: COLORS.gold, minWidth: 56, textAlign: "right", fontSize: 12 }}>
          +{Math.floor(session.seconds / 60)} cr
        </span>
        <div style={{ display: "flex", gap: 4 }}>
          <button
            onClick={startEdit}
            disabled={offline}
            title="Edit session"
            style={{
              width: 26,
              height: 26,
              padding: 0,
              background: "transparent",
              border: `1px solid rgba(212,165,72,0.3)`,
              color: offline ? "rgba(201,188,154,0.3)" : COLORS.creamDim,
              cursor: offline ? "not-allowed" : "pointer",
              opacity: offline ? 0.35 : 1,
              fontSize: 12,
              borderRadius: 2,
            }}
          >
            ✎
          </button>
          <button
            onClick={handleDelete}
            disabled={offline}
            title={confirmDel ? "Click again to confirm" : "Delete session"}
            style={{
              width: confirmDel ? "auto" : 26,
              height: 26,
              padding: confirmDel ? "0 8px" : 0,
              background: confirmDel ? COLORS.red : "transparent",
              border: `1px solid ${confirmDel ? COLORS.red : "rgba(178,57,57,0.4)"}`,
              color: offline ? "rgba(212,64,64,0.3)" : confirmDel ? COLORS.cream : COLORS.red,
              cursor: offline ? "not-allowed" : "pointer",
              opacity: offline ? 0.35 : 1,
              fontSize: confirmDel ? 10 : 14,
              borderRadius: 2,
              letterSpacing: confirmDel ? "0.1em" : 0,
              textTransform: confirmDel ? "uppercase" : "none",
              fontWeight: confirmDel ? 600 : 400,
            }}
          >
            {confirmDel ? "Confirm" : "×"}
          </button>
        </div>
      </div>
    </div>
  );
}
