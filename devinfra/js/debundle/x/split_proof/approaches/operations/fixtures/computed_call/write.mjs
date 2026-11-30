// split_proof ignores this ESLint directive. It recognizes globals by lexical scope.
/* global foo, key */
const n = 7;
// eslint-disable-next-line no-const-assign -- Exercise a write to the binding selected for extraction.
foo[key()]((n = 8));
export const result = n;
