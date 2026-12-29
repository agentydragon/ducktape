const UNITS = ["B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"];

/** Whole bytes below 1 KiB, else binary units to one decimal ("1.5 KiB", "50.0 GiB"). A `bigint` stays exact
 * beyond `Number.MAX_SAFE_INTEGER`; a `number` is rounded to whole bytes first. */
export function formatBytes(value: bigint | number): string {
  const bytes = typeof value === "bigint" ? value : BigInt(Math.round(value));
  let scale = 1n;
  let unit = 0;
  while (unit + 1 < UNITS.length && bytes >= scale * 1024n) {
    scale *= 1024n;
    unit++;
  }
  if (unit === 0) return `${bytes} B`;
  const tenths = (10n * bytes + scale / 2n) / scale;
  return `${tenths / 10n}.${tenths % 10n} ${UNITS[unit]}`;
}
