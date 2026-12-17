export let invocations = 0;
let later = 0;
const read = () => {
  invocations++;
  return later;
};
function setLater(value) {
  later = value;
}
const entries = [{ name: "read", run: read }];
const registry = Object.fromEntries(entries.map((entry) => [entry.name, entry]));
export const duringConstruction = invocations;
setLater(42);
export const result = registry.read.run();
