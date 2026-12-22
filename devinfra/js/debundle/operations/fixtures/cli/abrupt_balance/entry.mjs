export let balance = 0;

export function adjust(delta, reason) {
  try {
    balance = balance + delta;
    if (reason) throw reason;
    return balance;
  } finally {
    balance = balance + 1;
  }
}

export function read() {
  return balance;
}
