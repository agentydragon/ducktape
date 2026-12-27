# Modeling JavaScript in CoreJS

How to add language, builtin and Web API behavior to the model.

## Modeling an ECMAScript algorithm

Start with the operation that explains the example. Use the spec's names
for its inputs, records and internal slots. Share the operation and prove
its laws over those inputs. A built-in name can select an initial binding
or intrinsic implementation. After lookup, dispatch on the resolved value
and receiver. A special case needs a specific rule from the standard or
host contract. Check it through an alias and check a different value
under the original name.

For example, in `Math.max(1, (Math = other, 4))`, evaluate the reference
and perform [GetValue](https://tc39.es/ecma262/#sec-getvalue) once.
[EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) uses the function
already obtained and the original receiver. Evaluating the arguments can
redirect the _next_ lookup. If an argument throws, its writes persist and
the call does not happen. [EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew)
also obtains the constructor before evaluating arguments. This ordering
applies to user functions too. Compare the [machine's](../corejs/Machine/Basic.lean) saved call frames with
the [standalone controls](../cli/tests/runtime/standalone_builtins_test.mjs).

Document a semantic shortcut beside the Lean definition that implements it.

- **Algorithm.** Name the ECMA-262 abstract operation, internal method, or syntax-directed algorithm and link its stable section anchor. Use the specification's name when the Lean operation has the same contract.
- **Supported inputs.** State which values, receiver kinds, and realm assumptions the path accepts. Identify the guard or construction invariant that establishes each assumption.
- **Observable behavior.** Explain why combining, reordering, or omitting spec steps preserves the result, side effects, and abrupt completions on those inputs. Account for property lookups, user callbacks, and their order wherever they can run user code.

For example, CoreJS precomputes the module evaluation order for a synchronous graph. It visits requested modules in source order and runs each body after its dependencies. All bindings exist before evaluation, and imports point to the exporter’s cell, so a read in a cycle still sees the value or temporal dead zone at that point. An uncaught throw ends this run. These facts explain which parts of the spec’s cycle bookkeeping this evaluator can omit. [CoreJS linker](../corejs/Modules/ProgramLink.lean) · [ECMA-262 InnerModuleEvaluation](https://tc39.es/ecma262/#sec-innermoduleevaluation)

## Builtins and Web APIs

[CoreJS Runtime](../corejs/Runtime/) holds reusable models of builtins and Web APIs. Put ECMAScript builtin behavior in [`Runtime/ECMAScript/`](../corejs/Runtime/ECMAScript/) and Web API behavior in [`Runtime/Web/`](../corejs/Runtime/Web/), even when the API is also available outside a browser page. Group related modules by API family once there are several, as with `ECMAScript/Array/` and `ECMAScript/Function/`. Let the directory supply the family name, as in `Array/Push.lean`. The shared value, heap, evaluator, and `World` interfaces live in CoreJS.

[`World.respond`](../corejs/State/World.lean) dispatches each request to a handler with the expected reply type.
[`worldAnswer`](../corejs/Runtime/HostCall/Interaction.lean) installs the reply's private state before decoding it, including when a handler throws or declines.
If the handler has no answer, evaluation stops in the state that reached `worldAnswer`, after argument evaluation and handoff. An explicit `undefined` is a value.

- CoreJS keeps heap addresses in `Val`. Primitive calls pass a `Primitive` receiver and ordered arguments and return a `HostResult`.
- Direct observations return a `HostValue` (a host identity, Number bits or `undefined`). Property and binding reads can fall back to a represented `WVal`.
- Conversations pass `WVal` values and can request callbacks. An object crosses as an index into the evaluator's handed-object table. The evaluator checks that index on the way back, including when a callback throws.
- Property writes carry a `HostWrite`: a primitive, a host identity or a handed object with its callability.
  [Assignment](../corejs/Runtime/HostCall/Write.lean) reuses the object's first slot or appends a new one.
  Only `World.hostSet` for that receiver, string key, payload and current private state can
  [answer the write](../corejs/Runtime/HostCall/Interaction.lean). Assignment discards the returned
  primitive but keeps the reply's state, even on a throw. An unanswered write stops with the handed
  table intact. A reply need not store the assigned value: the setter decides what a later read sees.

[Web/EventTarget.lean](../corejs/Runtime/Web/EventTarget.lean) registers and removes listeners for a
synchronous startup, and each page classifies the receivers it exposes so the
default passive value comes from the DOM role rather than a page-specific name list.

Keep realm premises beside the APIs they describe. [`ECMAScript/Premises.lean`](../corejs/Runtime/ECMAScript/Premises.lean) records builtin binding identities and property observations. [`Web/Window/Premises.lean`](../corejs/Runtime/Web/Window/Premises.lean) records the corresponding Window startup observations. [`intrinsics/window.mjs`](../intrinsics/window.mjs) generates the globals of a browser page, `Web/Window/Standard.lean`, at build time. Other Web APIs, such as `MessageChannel`, can also run outside a Window realm. A premise about a method lookup establishes its identity. The evaluator still needs an implementation for the call. `HostProfile` selects realm observations, and `HostPromise` makes them obligations for checked moves.

[Web/DOM.lean](../corejs/Runtime/Web/DOM.lean) implements the allocations a modeled document makes: the div from `createElement`, its inline style object, detached canvases and images, text nodes, and AbortController construction. A deployment supplies `DOM.Features` for the Window, Document and inline-style members it observed. A member seen only through `in` supplies a presence result, while resolving both the ambient binding and the Window property to an interface object needs the interface observation. An unobserved member stays unanswered.

Keep captured values, feature observations, and startup world composition in the owning integration, such as the [page startup runner](../integration/page_startup/PageStartup/).
