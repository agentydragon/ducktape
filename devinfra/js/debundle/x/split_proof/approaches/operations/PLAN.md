# Next operations CLI milestones

Use a checked-in JavaScript input, operation log and Node consumer for each new runtime behavior. The pinned [Retrier integration test](../../integration/library_splits/retrier/README.md) now exercises an operations split against the real package consumer.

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
