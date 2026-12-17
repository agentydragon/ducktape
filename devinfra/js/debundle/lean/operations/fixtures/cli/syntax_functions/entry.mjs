function format(rows) {
  return rows
    .map((r) => r.label.trim())
    .filter((s) => s !== "")
    .map((v) => v.toUpperCase());
}

function collect(join, limit) {
  return join(1, 2, "marker", 3, 4, limit);
}

function scale(value) {
  return [0, value + 1, value * 2, 10];
}

function read({ value, ignored }) {
  return value + ignored.length;
}

function choose(left, right) {
  return Math.max(left + 2, right * 3);
}

function clamp(value) {
  return Math.max(-value, value);
}

export { format, collect, scale, read, choose, clamp };
