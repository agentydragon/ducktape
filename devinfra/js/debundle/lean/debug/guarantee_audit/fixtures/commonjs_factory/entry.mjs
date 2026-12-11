// Excalidraw's editor chunk: React's CommonJS factory runs at `He=ra(mo())`
// and calls `Symbol.for` inside a function.
import { Ve } from "./helper.mjs";
var po = Ve((W) => {
  W.element = Symbol.for("react.transitional.element");
});
var mo = Ve((Zm, go) => {
  go.exports = po();
});
var He = mo();
const table = { kind: "table" };
export const result = [typeof He.element, table];
