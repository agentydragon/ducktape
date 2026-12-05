# Splitter correctness

## Target

The target is to take the chunks of one captured deployment and produce readable JavaScript modules at the paths chosen by the spec author. The spec names the desired owners, bindings, and import priority. The certificate explains how to realize those choices on that capture. A reviewer should be able to start at an output such as `settings/store.js`, find the source units it owns, and inspect the evidence for each changed binding or evaluation boundary.

For a split of the captured graph, acceptance must establish three properties.

- Every executable source unit occurs exactly once at the owner named by the spec.
- Linking the entry exposes the same names and live bindings.
- Running the constructed and source CoreJS programs gives equal outcomes in every modeled world at every fuel, including effects before an abrupt ending.

The deployment also defines which public entry URLs clients may use, how their imports resolve, and which loader or host assumptions the claim needs. If a client can request another chunk after startup, the target covers the observable behavior of that request within the declared contract. This needs evidence beyond equality of the two initialization runs. [Public clients and deployment realization](docs/import_guarantees.md)

### Contiguous modules are not a requirement

Owner decision (2026-12-04): nothing in the splitter, the operations CLI, the selector resolver or the spec format may require each output module to be a contiguous run of source units. Rollup-style bundles often emit modules contiguously, and the Tana and Excalidraw specs may end up contiguous, but that is not evidence that every capture or every readable split is. Keep non-contiguous placement expressible and checkable:

- Treat contiguity as a heuristic or a diagnostic (e.g. the resolver's `sandwiched` spec-gap rows), never as an acceptance condition or a format restriction.
- Prefer designs that work for interleaved owners; where a shortcut only works for contiguous runs, keep the general path and make the shortcut an optimization.
- A change that would make non-contiguous specs hard to support later (schema, selector semantics, checker premises) needs the owner's sign-off first.

## What a deployment certificate should describe

- **The input graph.** Identify the captured chunk bytes and their URLs, the public entries, and the resolution inputs that affect them, such as an import map or the bundle loader's module table. A statement ordinal is local to a particular chunk. The verifier must resolve an evidence reference against that exact input.
- **The realization of the spec.** Account for the source units in each proposed output module, any binding renames, and the ordered import and export glue. An author should be able to cite a contiguous run of unchanged statements once. The verifier still accounts for every statement and checks references that cross into or out of the run.
- **The evidence for each changed boundary.** For a moved function, identify the bindings it captures. For an exchange of initializers, supply what the checker needs to prove their reads, writes, and abrupt outcomes permit the exchange. The checker derives the actual linked schedule from the proposed modules and verifies all the evidence together. Two individually valid extractions can introduce a cycle that reads an uninitialized binding when combined.

The certificate can name the relevant source facts and the reusable rule to apply. The verifier checks the rule’s premises against the graph. This lets many extractions share one Lean proof.

For example, suppose a main chunk registers a factory that calls `makeStore()`, and a lazy settings chunk first requests it when the user opens Settings. Extracting the factory body into a named function in `settings/store.js` could leave the original loader in charge of calling and caching it. The certificate would identify the registration, the captured bindings, and the call and cache used by subsequent requests. The check must establish that initialization still happens on the first request and that later callers still share the result. Moving `makeStore()` to the top level of a statically imported module would run it during startup and needs to be rejected when that timing is observable.

## Acceptance contract

Today the Lean result for a single source chunk carries the placement, live-export, and execution properties as fields of `IndexedInlineConstructor.Construction`. The checker uses the supplied statement lists and import/export glue, derives the linked execution order, and requires the original executable statement order. The spec and certificate remain independent inputs. [Construction](EsmSplit/CoreJS/IndexedInlineConstructor.lean) · [Format, scope, and worked example](approaches/ordered_plan/README.md#request-a-corejs-guarantee)

The verifier accepts evidence for one source chunk and an authored sequential placement with extracted declarations and a retained entry suffix. It checks every premise at split time using proof-producing code compiled with the tool. A rejected certificate leaves open whether different evidence could establish the placement. Producing a certificate is currently the user's responsibility.

The publication boundary links that proof to files. After printing the proposed graph, the CLI enumerates and reparses the complete output tree and checks it against the constructed CoreJS graph. The same certificate is required to check a tree already on disk. [Artifact check](EsmSplit/CoreJS/ConstructedOutput.lean)

## Trusted and tested

The theorem quantifies over CoreJS execution. Applying it to JavaScript relies on the parser, binding annotations, lowering and CoreJS model. Lean's kernel checks the proof at build time. The compiled checker, filesystem operations, and runtime are part of the implementation boundary. Node and browser tests exercise particular observations. [CoreJS tests](model/README.md) · [Import and deployment guarantees](docs/import_guarantees.md)

## Extending coverage

Represent each new premise as local, checkable evidence tied to a source unit, binding, or order constraint in the requested placement. Test combinations, alternative valid evidence, and a near miss where the precondition matters. Keep workload-specific observations in fixtures. See the [roadmap](CONSTRUCTION_ROADMAP.md) and the [earlier design and workload measurements](https://github.com/agentydragon/ducktape/blob/b02269550a/devinfra/js/debundle/lean/PLAN.md).
