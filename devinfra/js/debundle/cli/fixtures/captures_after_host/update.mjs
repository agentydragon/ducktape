/* global host */
const start = host();
let count = 1;
const bump = () => count++;
const previous = bump();
const kind = typeof bump;
const after = count;
const label = "ready";
export { start, previous, kind, after, label };
