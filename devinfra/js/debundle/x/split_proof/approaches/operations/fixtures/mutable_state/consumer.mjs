import { count, increment, read } from "./entry.mjs";

const observations = [[count, read()]];
for (let i = 0; i < 2; i++) {
  const returned = increment();
  observations.push([count, read(), returned]);
}
export { observations };
