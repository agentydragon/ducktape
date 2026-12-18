export function step(n) {
  return n + 1;
}

export function twice(n) {
  return n * 2;
}

export function run(n) {
  return twice(step(n));
}

export function reverse() {
  step = (n) => n - 1;
}
