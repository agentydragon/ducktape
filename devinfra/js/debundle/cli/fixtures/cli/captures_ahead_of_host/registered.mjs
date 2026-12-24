/* global host */
let count = 0;
const box = { v: 1 };
const next = () => {
  count = count + 1;
  box.v = count;
  return { id: box.v };
};
const bump = () => (count = 5);
const registered = host(() => box.v);
const start = host();
const first = next();
export { start, first, bump, registered };
