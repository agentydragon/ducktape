export const first = "Style-top-A4";
// Only the match window spans this comment and the unrelated declaration.
export function middle() {
  return "untouched";
}
export const second = "Style-end-Z6";
export function make(a, b) {
  return { first: a, second: b };
}
export const styles = make(first, second);
