let calls = 0;
const next = () => ++calls;
const keep = (...values) => values;
let source = { value: 1 };
const kept = keep(next(), ...[source]);
var copy = source;
export { calls, kept, source, copy };
