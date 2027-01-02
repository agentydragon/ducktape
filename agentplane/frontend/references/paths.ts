export function environmentPath(name: string): string {
  return `/environments/${encodeURIComponent(name)}`;
}

export function identityPath(name: string): string {
  return `/identities/${encodeURIComponent(name)}`;
}

export function sessionPath(id: string): string {
  return `/sessions/${encodeURIComponent(id)}`;
}

export function threadPath(uid: string): string {
  return `/threads/${encodeURIComponent(uid)}`;
}

export function actionRequestPath(uid: string): string {
  return `/actions/${encodeURIComponent(uid)}`;
}

export function storagePoolPath(uid: string): string {
  return `/volumes?pool=${encodeURIComponent(uid)}`;
}
