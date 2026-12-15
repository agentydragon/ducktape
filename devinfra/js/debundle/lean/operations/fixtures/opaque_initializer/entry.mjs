// split_proof ignores this ESLint directive. It recognizes globals by lexical scope.
/* global registry */
const seed = 7;
const token = registry.make(seed);
const current = registry.current;
export const result = registry.check(token, current);
{
  const same = token === current;
  console.log("same object", same);
}
