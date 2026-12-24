/* global host */
const start = host();
const twice = (x) => x + x;
const picked = twice(21);
const label = "ready";
export { start, picked, label };
