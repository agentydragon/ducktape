export let trace = "";
export function record(event) {
  trace += event + "\n";
}
