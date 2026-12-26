/* global host */
let count = 0;
const box = { v: 1 };
const next = () => {
  return { id: count + box.v, least: Math.min };
};
const bump = () => (count = 5);
const start = host(() => (Math.min = bump));
const first = next();
export { start, first, bump };
