// split_proof ignores this ESLint directive. It recognizes globals by lexical scope.
/* global report */
const scale = 6;
const answer = scale * 7;
const code = 1;
report(answer, code);
export const result = answer + code;
