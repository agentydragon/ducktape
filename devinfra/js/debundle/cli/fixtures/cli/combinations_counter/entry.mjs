export let calls = 0;

export function counter(start) {
  let value = start;
  return function advance(amount, reason) {
    calls = calls + 1;
    value = value + amount;
    if (reason) throw reason;
    return value;
  };
}

export const next = counter(4);
export const opening = next(2);
