import { phase } from "./prefix.mjs";
export let live = 0;
export const moved = 7;
function failAfterRead() {
  live = moved + phase;
  throw { name: "Stopped", seen: moved, live };
}
failAfterRead();
