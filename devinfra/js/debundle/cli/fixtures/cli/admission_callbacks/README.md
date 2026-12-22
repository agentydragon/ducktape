The ordered split moves the callback, setter and both cells together. Registering
the callback does not call it: the count is 0 during construction, then calling
it after the write returns 42 and leaves the count at 1. In `records.mjs`,
`early.yaml` would move that invocation into a dependency ahead of the write:
the result would be 0 and the count during construction would be 1.

Two registry builders should also certify under `config.yaml` with the same
observations: `entry.mjs`, which uses `Object.fromEntries`, and a loop that does
`for (const item of entries) registry[item.name] = item` on an empty record.
Neither builder invokes the stored callback. Add the source/output comparisons
as each form becomes supported.
