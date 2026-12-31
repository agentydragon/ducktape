const expiryFormat = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "long" });

export function formatPolicyExpiry(date: Date): string {
  return expiryFormat.format(date);
}
