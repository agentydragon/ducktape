export let transform = (value) => value;
export const original = transform;

export function replace(offset) {
  transform = (value) => value + offset;
  return transform;
}

export function apply(value) {
  return transform(value);
}
