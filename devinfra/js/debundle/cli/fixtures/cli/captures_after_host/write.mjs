/* global host */
const start = host();
let count = 1;
const bump = () => {
  count = 2;
  return "ready";
};
const picked = count;
const label = bump();
export { start, picked, label };
