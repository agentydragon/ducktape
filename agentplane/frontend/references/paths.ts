export function environmentPath(name: string): string {
  return `/environments/${encodeURIComponent(name)}`;
}

export function identityPath(name: string): string {
  return `/identities/${encodeURIComponent(name)}`;
}

export function sessionPath(id: string): string {
  return `/sessions/${encodeURIComponent(id)}`;
}
