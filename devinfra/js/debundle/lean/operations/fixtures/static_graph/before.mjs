export let trace = "";
export function record(event) {
  trace += event + "\n";
}

record("before provider");
