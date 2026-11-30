# Next operations CLI milestones

Use a checked-in JavaScript input, operation log and Node consumer for each new runtime behavior. The existing [Retrier fixture](../../integration/library_splits/retrier/README.md) provides a first real-package checkpoint. Attempt one helper extraction through the operations CLI and use its first refusal to decide which milestone to tackle next.

- [ ] **5. Reorder an independent initializer.** Allow a computed-bundle move that takes a literal declaration across one independent primitive initializer. Prove that exchange in the context of the unchanged surrounding units. Reject reversing two observable host calls.
- [ ] **6. Move mutable state with its writers.** Extract `let count = 0` and its increment function into one worker. Have a reader in the entry observe 0, 1 and 2 across calls. Refuse a placement that leaves an assignment to the imported binding.
- [ ] **7. Extract from an existing acyclic ESM graph.** Start with a consumer that imports a provider. Extract a private provider helper and run the original consumer against both trees. Check the public live binding and initialization trace. The [static provider fixture](../ordered_plan/linked/fixtures/static_provider_boundary/) and [pinned Zod graph](../../integration/library_splits/ZOD_V3_STATIC_GRAPH.md) provide inputs.
- [ ] **8. Extract a lazy cached factory body.** Keep registration and caching in their original owner. Check that startup never runs the factory, the first request runs it once, and subsequent requests return the identical object.
