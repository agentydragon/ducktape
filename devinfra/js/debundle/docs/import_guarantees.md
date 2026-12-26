# What a split guarantees to clients and deployments

The checker proves one thing: the split module graph [behaves like the original graph](../cli/ALGORITHM.md). Two more things
must be true of a deployed split, and the checker does not prove them.

## Public clients

Name the public entry points, including subpaths. What clients see through them must stay the same: export names and
aliases, calls, mutation, identity, effects before a throw, and evaluation order where they can observe it. A client that
reads a public default before a reassignment gets a different function than one that reads it after.

New files are private. A client that imports or lists them is outside the guarantee, unless the deployment hides them.
Checking one caller says something about that caller only.

## Deployment realization

The host must resolve every public specifier and every import between files to the checked modules, with one instance of
each and with the same external dependencies. Module format, package scope, resolution and caching are facts about the
host. Comparing two graphs does not establish them, and neither does copying a manifest. The
[premises](../cli/README.md#host-section) name what the checker assumes.
