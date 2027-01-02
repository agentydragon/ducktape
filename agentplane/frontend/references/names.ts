/** The label shared by App references and text-only notifications. */
export function referenceName(uid: string, name?: string): string {
  return name || uid.slice(0, 8);
}

export function referenceText(kind: string, uid: string, name?: string): string {
  return `${kind} ${referenceName(uid, name)}`;
}
