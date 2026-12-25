# Writing a [scan prompt](scans/README.md)

Address the agent directly. Include `@../shared_context.md` on its own line for the [review workflow](shared_context.md).

## Define the finding

Show the failing pattern, a correction and a legitimate near miss. Give enough context to tell them apart. Prefer a structural test over a list of known names. For a forwarder, inspect single-call bodies for validation, transformation, error handling and interface obligations.

## Specify discovery and verification

Give each tool a role, its blind spots and likely false positives. Include a mandatory discovery step covering the whole target tree. Where no reliable scan exists, require manual review.

| Role                 | When to use it                                                              | Example                                                                                    |
| -------------------- | --------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| Mandatory first pass | Surfaces concrete candidates a spot check could miss, even at low precision | [Single-statement functions](scans/trivial_forwarders.md) include protocol implementations |
| Recommended          | Speeds up or prioritizes required reading                                   | Search for `asyncio.gather` when reviewing task lifetimes                                  |
| Optional hint        | Weak proxy for a contextual judgment                                        | Short names when looking for ambiguous identifiers                                         |

Link existing [scanners](scans/BUILD.bazel). For a new helper, describe inputs, detection rule and output locations. See [signature-only review](scans/useless_comments_and_docs.md#signature-only-skeleton-review). Spell out where to read beyond the matches and how to verify the change.
