# Whole Lodash `isLength.js` module

The test pins the shipped `isLength.js` and its consumer, `isArrayLike.js`,
from `lodash-es@4.18.1`. The source has a `var` constant, a function
declaration, and `export default isLength`. Node checks boundary values
and verifies that each consumer call reads the original length getter once.

Two small modules run the same function reassignments. The default expression
snapshots the initial function. A default export list keeps the live cell and
reflects the reassignment.

```sh
bbr test //devinfra/js/debundle/x/split_proof/integration/library_splits:lodash_is_length_test --test_output=all
```
