# Plan: follow external calls through contracts

Stages 1 to 3 compare two orders with an empty [environment model](GLOSSARY.md#outside-code). They prove
`all-outcomes` and nothing weaker. The later stages keep that level. A move past a call that can really throw changes
what startup does, so it stays refused.

## Workflow to support

1. Split with no contracts at all, not even for JavaScript built-ins.
2. A refusal names the statement that moved, the one it cannot pass, and how the two programs could differ.
3. The refusal also offers the contract that would settle it.
4. The user accepts that contract, or drops the move.

Step 2 works. Example of a contract: `document` starts out as an object, its `all` property is truthy, and reading it
neither throws nor runs code of ours.

## TODO

- [ ] **Stage 4: contracts for externals.** The product program steps through a call that has a contract, and compares
      the arguments on both sides. Both orders must call the same externals in the same order with equal arguments, so
      the event traces are equal. A contract states:
  - that the call returns, and what it returns: a fixed value, or an unknown one that both orders share;
  - whether it reads the content of an object it gets, which must then be equal at the call;
  - whether it keeps the object, which then escapes;
  - whether it calls back into the program, now or later;
  - which earlier answers stay valid after it. Today every promise lapses at the first unknown statement.
  - Start with `Symbol.for`, which React's setup calls first, then `Object.prototype` without a given key, which the
    enum shape in [`orders_test`](Relational/Test.lean) needs.
- [ ] **Name the missing contract.** `Obstacle.unknown` already holds the reason. Turn it into the contract to add.
- [ ] **Stage 5: follow bundled calls to their end.** The interpreter gives up on some code that has no external call,
      such as `new Map(...)`, classes that extend `Error`, and bundler wrappers around whole modules. Every such call
      that it follows lets other statements pass at `all-outcomes`.
- [ ] **Stage 6: local memory that differs at a synchronization point.** With a call that has a contract, the orders may
      hold different local memory while it runs, because it cannot stop startup there. Compare local memory when it
      escapes, and at the end. Without a contract the whole memory must be equal, as now.
- [ ] **Run beside the current checker** on the recorded tests and real specs. Retire a rule once this checker accepts
      everything that the rule does, at the same guarantee and similar cost.

## Open decision

Should the guarantee become observational equivalence? `all-outcomes` also compares objects that nothing can reach any
more. So it refuses to move a temporary object across an unknown call that might throw, although no code could tell.
