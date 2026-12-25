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
  // eslint-disable-next-line no-func-assign -- The caller must see the new value of this function binding.
  step = (n) => n - 1;
}
