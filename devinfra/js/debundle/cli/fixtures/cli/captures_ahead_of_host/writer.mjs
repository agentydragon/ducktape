/* global host */
let count = 0;
const box = { v: 1 };
const next = () => {
  return { id: count + box.v };
};
const bump = () => (count = 5);
const start = host(bump);
const first = next();
export { start, first, bump };
