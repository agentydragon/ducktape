// This ESLint directive does not affect split_proof's lexical scope analysis.
/* global enabled, register, raise, report, runCallback */
const tag = 7;
if (enabled) {
  register(() => tag);
}
{
  let tag = 1;
  tag++;
  report("block", tag);
}
try {
  raise();
} catch (tag) {
  // Exercise assignment to the catch-local shadow of the extracted tag.
  // eslint-disable-next-line no-ex-assign
  tag++;
  report("catch", tag);
} finally {
  report("finally", tag);
  runCallback();
}
export const result = tag;
