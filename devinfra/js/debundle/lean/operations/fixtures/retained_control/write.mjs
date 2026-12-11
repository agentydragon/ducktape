// This ESLint directive does not affect split_proof's lexical scope analysis.
/* global register */
const tag = 7;
try {
  register(() => {
    // eslint-disable-next-line no-const-assign
    tag++;
  });
} finally {
  console.log(tag);
}
export const result = tag;
