// React-style setup. At top level `Symbol.for` lowers as an opaque unit; the
// `console.log` after it ends the run `unknown` in every identity-answering world.
const REACT_ELEMENT = Symbol.for("react.element");
console.log("before");
const table = { kind: "table" };
export const result = [typeof REACT_ELEMENT, table];
