export let value = 0;
export function step(digit) {
  value = value * 10 + digit;
  return value;
}
