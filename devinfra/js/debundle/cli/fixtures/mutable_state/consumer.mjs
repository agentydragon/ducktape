import { count, increment, read, subtract } from "./entry.mjs";

const observations = [[count, read()]];
for (const write of [increment, increment, () => subtract(3), increment]) {
  const returned = write();
  observations.push([count, read(), returned]);
}
export { observations };
