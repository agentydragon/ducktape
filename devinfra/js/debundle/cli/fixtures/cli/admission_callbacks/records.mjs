export let invocations = 0;
let later = 0;
const read = () => {
  invocations++;
  return later;
};
function setLater(value) {
  later = value;
}
const item = { name: "read", run: read };
export const direct = { read: item };
export const computed = { [item.name]: item };
export const duringConstruction = invocations;
setLater(42);
export const result = computed.read.run();
