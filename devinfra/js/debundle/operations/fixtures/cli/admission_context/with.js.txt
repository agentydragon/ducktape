export const value = 1;
export function read(obj) {
  with (obj) {
    return value;
  }
}
