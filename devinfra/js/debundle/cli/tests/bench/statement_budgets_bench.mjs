import { test } from "node:test";

import { certifyEquivalence, movedLeaf, stageMove } from "../../check_move.mjs";

// Every statement has an exact budget, so most of the time goes into finding
// budgets. Compare two sizes to see how the cost of one statement grows.
const groups = Number(process.argv[2]);

test(`moves constants past ${6 * groups} statements with exact budgets`, () => {
  const rows = [];
  const moved = [];
  for (let i = 0; i < groups; i++) {
    if (i % 5 === 4) moved.push(rows.length);
    rows.push(
      `const k${i} = ${i};`,
      `const o${i} = { a: ${i}, b: "x${i}" };`,
      `const f${i} = (x) => x + ${i};`,
      `let s${i} = k${i} + 1;`,
      `s${i} += f${i}(2);`,
      `o${i}.a = s${i};`
    );
  }
  rows.push(`export const result = [s0, s${groups - 1}];`);
  const { entry, operation, out } = stageMove(rows.join("\n"), moved, movedLeaf);
  certifyEquivalence([entry, operation, out]);
});
