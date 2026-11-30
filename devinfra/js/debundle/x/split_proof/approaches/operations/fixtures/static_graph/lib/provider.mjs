const step = 3;
export let current = 0;
export function advance() {
  current = current + step;
}
console.log("provider ready", current);
