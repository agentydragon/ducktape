import { tag } from "./vendor.js";

function early() {
  return tag`a${1}b`;
}
function late() {
  return tag`c${2}d`;
}
export const result = [early, late];
