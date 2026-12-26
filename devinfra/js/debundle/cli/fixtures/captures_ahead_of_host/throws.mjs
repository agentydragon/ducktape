/* global host */
let count = 0;
const box = { v: 1 };
const next = () => {
  count = count + 1;
  throw box.v;
};
const bump = () => (count = 5);
const start = host();
const first = next();
export { start, first, bump };
