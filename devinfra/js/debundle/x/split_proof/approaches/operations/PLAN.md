# Next operations CLI milestones

Use a checked-in JavaScript input, operation log and Node consumer for each new runtime behavior. The pinned [Retrier integration test](../../integration/library_splits/retrier/README.md) now exercises an operations split against the real package consumer.

## Apply the same proof across an existing ESM graph

The whole-graph checker now proves each initializer exchange in its linked
prefix. The [graph fixture](fixtures/graph_exchange/) exercises both entry shapes.
[Graph constructor and checker](../../EsmSplit/Approaches/Operations/Graph.lean)

- [x] Use the composed exchange checker on the linked schedule of the entire
      graph. Keep checking captured cells, every original module's public live
      bindings, and the reread output. Exercise the same safe reorder through both
      CLI input shapes. Refuse a graph where the proposed order reverses startup
      effects across modules.

## Keep writer groups and factory extraction independent of fixture size

- [ ] A factory table can already contain several synchronous methods with
      literal string keys. Its entire declaration is the selectable unit. Give
      nested callables a source identity and prove an extraction that preserves
      captures, receiver, and observable function identity at the registration
      site. Exercise moving one method while another stays and extracting an
      inline registration callback. Keep cache ownership in the entry and check
      the factory call count and returned object identity across repeated requests.
      Refuse a move that changes the receiver or captured cell.
      [Lazy factory fixture](fixtures/lazy_factory/)

      [Whole registration statements](fixtures/factory_registration/) already move
      by their original ordinal. Splitting `register(x => x)` into
      `export const callback = x => x` and `register(callback)` introduces a
      worker binding cell and changes the closure's allocation region.
      [NormalEquivalent](../../EsmSplit/CoreJS/LinkedBehavior.lean) compares
      the entire final state. [ReachFrame.replace](../../EsmSplit/CoreJS/Request/Frame.lean)
      can frame an inaccessible region. The registered closure is reachable.
      A new proof must relate its address, aliases and captured cells across
      allocations and host calls, including reentrant calls. For an object
      literal method it must also preserve the home object and property
      descriptor, or check source conditions that make the difference unobservable.
