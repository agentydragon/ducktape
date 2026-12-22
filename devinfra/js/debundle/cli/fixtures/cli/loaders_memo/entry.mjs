const slots = [];
function loadLabel(cache, label) {
  let memo;
  return (
    cache[0] !== label
      ? ((memo = async (id) => {
          const base = `load:${label}`;
          return `${base}:${id}`;
        }),
        (cache[0] = label),
        (cache[1] = memo))
      : (memo = cache[1]),
    memo
  );
}
// Same callback, but no assignment to memo: it must not match the selector.
// eslint-disable-next-line no-unused-vars -- Negative selector control.
function otherLabel(cache, label) {
  let memo;
  return (
    cache[0] !== label
      ? (async (id) => {
          const base = `load:${label}`;
          return `${base}:${id}`;
        },
        (cache[0] = label),
        (cache[1] = memo))
      : (memo = cache[1]),
    memo
  );
}
export let result;
loadLabel(
  slots,
  "first"
)("a").then((value) => {
  result = value;
});
export { loadLabel };
