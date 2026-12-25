let value = 0;

export function read(replacement) {
  if (replacement !== undefined) value = replacement;
  return value;
}

export function advance() {
  value++;
}
