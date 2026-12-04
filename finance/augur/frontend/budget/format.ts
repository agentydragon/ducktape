export const UNGROUPED_FAMILY = "_ungrouped";

export function fmtMonth(iso: string) {
  // iso: "YYYY-MM-DD" — render as "Jul '25" so 12 months fit on a row of pills.
  const [yearStr, monthStr] = iso.split("-");
  const month = Number(monthStr);
  const names = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
  return `${names[month - 1]} '${yearStr.slice(2)}`;
}

export function fmtFamily(family: string) {
  if (family === UNGROUPED_FAMILY) return "Ungrouped";
  return family.replace(/_/g, " ").replace(/\b\w/g, (c) => c.toUpperCase());
}
