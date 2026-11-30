# Next operations CLI milestones

Use a checked-in JavaScript input, operation log and Node consumer for each new runtime behavior. The pinned [Retrier integration test](../../integration/library_splits/retrier/README.md) now exercises an operations split against the real package consumer.

## Prove a requested evaluation order by composing exchanges

On the computed-initializer path, Lean finds the first difference between the
original and candidate schedules and tries one adjacent exchange. One of the
two declarations must be a literal `const`. The rest of the executable order
must match. Each move compares its cumulative placement with the original
program, so two individually valid crossings can still fail on the second
move. The literal-and-alias-only path already checks multiple reordered pairs.
[Move checker](../../EsmSplit/Approaches/Operations/Move.lean) ·
[Adjacent exchange proof](../../EsmSplit/CoreJS/ExactProjectedSwap.lean)

- [ ] Given the two linked schedules, use their stable unit IDs to bring each
      requested unit forward across its intervening neighbors. Check each exchange
      in the prefix where it would actually run. Compose the proofs by induction
      on the list of exchanges, with an empty list for unchanged order. Check every
      intermediate operation in a log before accepting the next.
- [ ] Make eligibility depend on what the two initializers read and write and
      what evaluation can observe. Start with independent primitive computations
      whose operands are proved initialized and whose writes target distinct cells.
      Two computed initializers should be eligible when those facts hold. An
      unproved dependency, coercion, or host effect must still block a crossing.
- [ ] Extend the [initializer exchange fixture](fixtures/initializer_exchange/).
      Move a literal past several independent computations in one request, then
      reach the same order by accumulating exchanges across requests. Include a
      computed/computed exchange. In a negative case, make an early crossing safe
      and a later one read a binding before initialization. Also try reversing two
      observable calls. Compare exports and the call trace in Node for accepted
      logs, and check that a refusal publishes no files.

## Apply the same proof across an existing ESM graph

Discovery already follows transitive static imports and deduplicates shared
dependencies. The first move chooses **one import-free original module**.
Later moves can split its generated workers. All other original modules keep
their placement. The whole-graph check also requires identical non-inert
execution order, even when the provider alone proves an exchange.
[Graph constructor and checker](../../EsmSplit/Approaches/Operations/Graph.lean)

- [ ] Use the composed exchange checker on the linked schedule of the entire
      graph. Keep checking captured cells, every original module's public live
      bindings, and the reread output. Exercise the same safe reorder through both
      CLI input shapes. Refuse a graph where the proposed order reverses startup
      effects across modules.
- [ ] Track each unit by original module and ordinal, with its current owner
      recorded separately. Resolve each move against that ownership table so one
      log can extract from several original modules, including an importer that
      uses an existing provider's bindings. Rebuild and check the whole acyclic
      graph after each move. Extend the [graph fixture](fixtures/static_graph/)
      with two modules that both have a unit 0, move from each, then split a
      generated worker. Check the unchanged consumer's startup trace and live
      reads, and refuse a stale owner or a newly introduced cycle.

## Keep writer groups and factory extraction independent of fixture size

- [ ] Exercise the existing writer rule with two closures that update the same
      binding and a reader in another module. Today one move can already take
      multiple declarations, and the checker visits every writer. Both closures
      must stay with the binding. Move the group together, then try leaving just
      one writer behind. [Mutable-state fixture](fixtures/mutable_state/)
- [ ] A factory table can already contain several synchronous methods with
      literal string keys. Its entire declaration is the selectable unit. Give
      nested callables a source identity and prove an extraction that preserves
      captures, receiver, and observable function identity at the registration
      site. Exercise moving one method while another stays and extracting an
      inline registration callback. Keep cache ownership in the entry and check
      the factory call count and returned object identity across repeated requests.
      Refuse a move that changes the receiver or captured cell.
      [Lazy factory fixture](fixtures/lazy_factory/)
