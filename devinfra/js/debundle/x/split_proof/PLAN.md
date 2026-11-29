# Splitter correctness

## Target

Given the source, an authored placement spec, and a certificate, the checker either explains a failed precondition or constructs the requested split. Acceptance carries three obligations.

- Every executable source unit occurs exactly once at the owner named by the spec.
- Linking the entry exposes the same names and live bindings.
- Running the constructed and source CoreJS programs gives equal outcomes in every modeled world at every fuel, including effects before an abrupt ending.

The current Lean result carries these properties as fields of `IndexedInlineConstructor.Construction`. The checker uses the supplied statement lists and import/export glue, derives the linked execution order, and requires the original declaration order. The spec and certificate remain independent inputs. [Construction](EsmSplit/CoreJS/IndexedInlineConstructor.lean) · [Format, scope, and worked example](README.md#request-a-corejs-guarantee)

## Acceptance contract

The verifier accepts evidence for one source chunk and an authored sequential declaration placement. It checks every premise at split time using proof-producing code compiled with the tool. A rejected certificate leaves open whether different evidence could establish the placement. Producing a certificate is currently the user's responsibility.

The publication boundary links that proof to files. After printing the proposed graph, the CLI enumerates and reparses the complete output tree and checks it against the constructed CoreJS graph. The same certificate is required to check a tree already on disk. [Artifact check](EsmSplit/CoreJS/ConstructedOutput.lean)

## Trusted and tested

The theorem quantifies over CoreJS execution. Applying it to JavaScript relies on the parser, binding annotations, lowering and CoreJS model. Lean's kernel checks the proof at build time. The compiled checker, filesystem operations, and runtime are part of the implementation boundary. Node and browser tests exercise particular observations. [CoreJS tests](model/README.md) · [Import and deployment guarantees](docs/import_guarantees.md)

## Extending coverage

Represent each new premise as local, checkable evidence tied to a source unit, binding, or order constraint in the requested placement. Test combinations, alternative valid evidence, and a near miss where the precondition matters. Keep workload-specific observations in fixtures. See the [roadmap](CONSTRUCTION_ROADMAP.md) and the [earlier design and workload measurements](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/x/split_proof/PLAN.md).
