function nextValue(value) {
  return value + 3;
}
export let current = 0;
export function advance() {
  current = nextValue(current);
}
console.log("provider ready", current);
