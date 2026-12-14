export let history = "";
export let value = false;
export function record(event) {
  history = history + event + "|";
}
export function setValue(next) {
  value = next;
}
export function first(callback) {
  record("first");
  callback(true);
  record("first-return");
  return value;
}
