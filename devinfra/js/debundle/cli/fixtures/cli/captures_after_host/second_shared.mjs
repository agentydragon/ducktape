/* global host */
const box = { v: 1 };
const start = host();
const again = host(box);
const picked = box.v;
const label = "ready";
export { start, again, picked, label };
