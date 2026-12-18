export let current = 7;
export const snapshot = read();
export function read() {
  return current;
}
