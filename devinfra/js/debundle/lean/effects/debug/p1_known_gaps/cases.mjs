// Programs the analysis accepts in an order Node runs differently: the limits of premise P1 (see README.md). Run with
//   CASES=debug/p1_known_gaps/cases.mjs node run.mjs
// from `effects`: each `FAIL … WRONG ACCEPT` is a known limit. A line that passes means a limit is gone:
// move the case to `cases.mjs`.
export const premises = {};
const gap = (name, source, order) => ({ name, source, reorders: [{ order, behavior: "differs" }] });
export const cases = [
  gap(
    "the legacy static state of RegExp that exec writes",
    `
/(a)(b)/.exec("ab");
const first = RegExp.$1;
console.log(first);
`,
    [1, 0, 2]
  ),
];
