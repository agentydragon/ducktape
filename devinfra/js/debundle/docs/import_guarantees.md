# What a split guarantees to clients and deployments

The checker proves that the split module graph [behaves like the original graph](../cli/ALGORITHM.md).
Deployments must also respect the client and host boundaries below.

## Public clients

Name the public entry points, including subpaths. What clients see through them must stay the same: export names and
aliases, calls, mutation, identity, effects before a throw, and evaluation order where they can observe it. A client that
reads a public default before a reassignment gets a different function than one that reads it after.

The [finite client proof](../checker/Graph/Client.lean) covers the checked public entry after normal CoreJS
startup. It includes saving a closure before another call replaces it and reading the live binding in a
microtask. It does not cover other subpaths, clients that import or list private files, or arbitrary host code.

## Deployment realization

The host must resolve every public specifier and every import between files to the checked modules, with one instance of
each and with the same external dependencies. Module format, package scope, resolution and caching are facts about the
host. Comparing two graphs does not establish them, and neither does copying a manifest. The
[premises](../cli/README.md#host-section) name what the checker assumes.
