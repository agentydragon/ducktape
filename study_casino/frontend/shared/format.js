export function fmtClock(sec) {
  sec = Math.max(0, Math.floor(sec));
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

export function fmtHoursMin(sec) {
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (h === 0) return `${m}m`;
  return `${h}h ${m}m`;
}

// Credits are decimal (integer millicredits server-side); always show 1 decimal place.
export function fmtCredits(credits) {
  return (credits ?? 0).toFixed(1);
}

// Epoch-ms timestamp as month, day and time in the browser's locale; `extra` adds
// Intl.DateTimeFormat fields (e.g. `{ year: "numeric" }`).
export function fmtDateTime(ms, extra = {}) {
  return new Date(ms).toLocaleString([], {
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
    ...extra,
  });
}
