# Extending certificate coverage

The [current certificate](README.md#request-a-corejs-guarantee) realizes ordered declarations in one source chunk. Extending it requires a sound way to discharge each additional obligation imposed by a requested placement.

| Placement                                                 | Additional evidence to check                                                                                                                                                 |
| --------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Exchange two initializers                                 | Identify the source units and prove the exchange preserves binding reads, effects and abrupt outcomes in context. Compose exchanges into the actual linked evaluation order. |
| Move a declaration referenced by a closure                | Check its lexical references and the live cells they will read or modify after the move.                                                                                     |
| Move a standalone export or split across existing imports | Account for the original export row or import edge, its live binding, evaluation order and module identity.                                                                  |
| Split a deployment with external consumers                | Specify the client observations and the runtime assumptions needed to connect the checked graph to deployed files.                                                           |

Each extension should work across combinations of placements. Exercise it with authored fixture certificates, a failed premise, and a disk mutation. The public checker must consume all evidence needed for acceptance. A future search tool could propose certificates through the same file format and would carry no authority to approve them.

[Proof contract](PLAN.md) · [Historical implementation roadmap](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/x/split_proof/CONSTRUCTION_ROADMAP.md)
