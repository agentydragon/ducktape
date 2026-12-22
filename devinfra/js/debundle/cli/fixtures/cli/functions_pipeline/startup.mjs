export function step(n) {
  return n + 1;
}

export function reverse() {
  // eslint-disable-next-line no-func-assign -- Compare snapshots on either side of the replacement.
  step = (n) => n - 1;
}

export const saved = step;
reverse();
export const after = step;
