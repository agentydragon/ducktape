// Programs the analysis accepts in an order Node runs differently: limits of its general rules (see README.md). Run with
//   CASES=debug/general_known_gaps/cases.mjs node run.mjs
// from `effects`: each `FAIL … WRONG ACCEPT` is a known limit. A line that passes means a limit is gone:
// move the case to `cases_general.mjs`.
export const premises = {};
const gap = (name, source, order) => ({ name, source, reorders: [{ order, behavior: "differs" }] });
export const cases = [
  gap(
    "console.log of an object that holds a util.inspect.custom method (Node only)",
    `
const o = { n: 0 };
const obj = { [Symbol.for("nodejs.util.inspect.custom")]() { o.n = 1; return "x"; } };
console.log({ nested: obj });
const w = o.n;
console.log(w);
`,
    [0, 1, 3, 2, 4]
  ),
];
