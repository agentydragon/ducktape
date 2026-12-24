let source = { value: 1 };
const next = () => {
  source = { value: 2 };
  return 1;
};
const keep = (...values) => values;
const kept = keep(next(), source);
let copy = source;
export { kept, source, copy, next };
