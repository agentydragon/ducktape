# Extending certificate coverage

The [current certificate](README.md#request-a-corejs-guarantee) extracts declarations from one source chunk and checks the remaining statements in the entry against their original execution order and bindings. Extending it requires a sound way to discharge each additional obligation imposed by a requested placement.

## First deployment milestone

Use a pinned public multi-chunk fixture with a real consumer. Choose one useful group of declarations for a readable module and leave the remaining code in its original chunks. Commit the deployment description, spec, and handwritten certificate together. A passing milestone should demonstrate all of the following.

1. From the public entry, resolve the original dependencies against the capture and validate every referenced source range and binding. Changing a referenced chunk or redirecting an import to a different module must invalidate the evidence.
2. Apply the extraction, link the complete source and proposed graphs, and check the bindings and evaluation order across the boundary with the unchanged code. A mutation that reads an uninitialized binding or changes an observable effect before a throw must fail.
3. Publish and independently check the exact emitted tree with the same certificate. Alter an emitted import to use a different binding and require disk verification to reject it. Exercise the consumer through its public entry on the original and emitted trees and record the observed behavior alongside the proof result.

## Growing beyond the first extraction

Extend this fixture with a second extraction. Check a valid combination and a pair that works separately but creates an observable early read when combined. For a lazy-loaded chunk, exercise startup, first request, and repeated requests. Check an eager variant that moves a visible effect to startup and a variant that creates a fresh object on the second request. The checker should identify the failed obligation in each case. [Factory example and target contract](PLAN.md#what-a-deployment-certificate-should-describe)

| Placement                                                 | Additional evidence to check                                                                                                                                                 |
| --------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Exchange two initializers                                 | Identify the source units and prove the exchange preserves binding reads, effects and abrupt outcomes in context. Compose exchanges into the actual linked evaluation order. |
| Move a declaration referenced by a closure                | Check its lexical references and the live cells they will read or modify after the move.                                                                                     |
| Move a standalone export or split across existing imports | Account for the original export row or import edge, its live binding, evaluation order and module identity.                                                                  |
| Extract a lazy factory body                               | Tie its original registration, captured bindings, invocation, and cache to the proposed code. Preserve first-use effects and shared result identity.                         |
| Split a deployment with external consumers                | Specify the client observations and the runtime assumptions needed to connect the checked graph to deployed files.                                                           |

Each extension should work across combinations of placements. Exercise it with authored fixture certificates, a failed premise, and a disk mutation. The public checker must consume all evidence needed for acceptance. A future search tool could propose certificates through the same file format and would carry no authority to approve them.

[Proof contract](PLAN.md) · [Historical implementation roadmap](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/x/split_proof/CONSTRUCTION_ROADMAP.md)
