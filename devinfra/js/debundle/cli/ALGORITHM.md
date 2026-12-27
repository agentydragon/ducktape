# How the checker compares two statement orders

A split runs the same statements as the original program, in a different order. The checker runs both orders side by
side and proves that they do the same. There is one algorithm, one pass over each order, and one guarantee,
`all_outcomes`. No rule looks at the form of a statement. Terms: [glossary](../docs/glossary.md).

## What an accepted split guarantees

`P` is the original linked program and `Q` the split one. For every host world `w` that keeps the promises named in the
verdict, every display `d` and every result `r`:

```text
StartupEnds w d P r ↔ StartupEnds w d Q r
Ends w d P r        ↔ Ends w d Q r
```

`StartupEnds` is about the moment before the first queued job runs, `Ends` about the whole run. The model runs a program
with a bound on its steps, and a program ends with `r` if some bound gives `r`. So both programs have the same result, and
one runs forever only if the other does. The result includes memory, output, pending jobs, throws and stops. How many
steps each program takes is not part of it, and neither is what a program did before it ran forever. Both entries export the same
cells. This is [`Certified`](../checker/Compare/Certify.lean). [SPEC](SPEC.md#acceptance) says what else must
hold before files are published.

The [graph check](../checker/Graph/Module.lean) refuses to create a file that a literal `import()` may load. With
`root_url`, it resolves the request against the importer's served URL before checking whether it falls under that root.

## The comparison

1. **Line up.** [`certify`](../checker/Compare/Certify.lean) checks that both programs link to the same
   memory, export the same cells, and run the same statements in the same scopes.
   The linker gives a statement only the bindings of its [free names](../corejs/Modules/ProgramLink.lean), so equal
   scopes are equal lists.
2. **Follow.** Each order advances on its own through the statements the model can run without outside code. Each such
   statement gets a [summary](../checker/Footprint/Summary.lean): what it reads, what it writes,
   and whether it throws. Summaries in a row compose into one
   [`Effect`](../checker/Compare/Effect.lean).
3. **Synchronize.** A statement that the model cannot run, such as a call to an unknown function, stops both orders.
   Both must stop at the same statement, with equal memory. Then whatever it does, it does the same
   in both. [`Product.lean`](../checker/Compare/Product.lean) compares the composed effects there.
4. **Forget.** An unknown statement may change everything it can reach.
   [`Known`](../checker/Footprint/Known.lean) keeps memory that has not
   [escaped](../checker/Footprint/Visible.lean). A binding that may have changed gets a typed checker
   [symbol](../checker/Footprint/Symbol.lean), such as "`x` after statement 4". It is distinct from every host
   identity, can be copied, and cannot be inspected.
5. **Repeat** until both orders end or throw.

Statements between two synchronization points need not commute in pairs, because whole effects are compared. Nothing
searches for a sequence of swaps, so a refusal does not depend on search order.

### Example

```js
const a = {};
const b = [];
start(a);
const c = 1;
```

Both `b, a, start(a), c` and the original order reach `start(a)` with the same two objects, so the split passes even
though nobody knows what `start` does. Moving `c` ahead of `start(a)` is refused. If `start` throws, `c` is set in one
program and not in the other.

### Lexical cells

[Lowering](../corejs/Lowering/Locals.lean) uses the original source unit and a canonical
binder number for each nested binding. A parameter initializer that reads an outer variable
therefore reaches that cell even when the function body declares a variable of the same name.
The two halves of a derived constructor share these keys. Opaque calls still receive captured
cells in the resolver's order. On readback, the staged syntax check compares the partition of
identifier sites into binders; the independent CoreJS decode reconstructs the keys using the
original unit ordinals.

### Following a machine step

The [interpreter](../checker/Footprint/Interpreter.lean) uses the [machine](../corejs/Machine/Basic.lean)
equations for entering a control, resuming a frame and unwinding a throw. For a step that only moves
control, Lean proves at build time that the result is independent of the state and world. The checker
runs that equation once and records no reads or edits. For example, entering a `finally` during unwind
just saves the pending throw. Catching it in a named binding instead needs a rule for allocating the
binding. If a step needs an operation the checker cannot follow, the statement gets no summary.

### Loops

The checker follows the loop's test, body and update in execution order. It copies the initializer's `let`
bindings into fresh cells before the first test and before each update. Closures can therefore keep a previous
iteration's value. A loop that exceeds the checker's work bound gets no summary.

Top-level `for-in` loops with a `let` or `const` head shadow all names in the binding pattern while
evaluating the source. Each iteration binds the enumerated string in fresh cells, evaluating
computed keys and defaults at that point. A `var` head instead writes the
hoisted module binding once per key, so closures share that binding and an empty enumeration
leaves its value alone. An identifier assignment head (`for (k in obj)`) can target an existing
module declaration. The source is evaluated once before
any assignment, so an empty enumeration makes no write even if `k` is a constant.
For a member target (`for (obj[key] in src)`), each iteration evaluates the receiver and then the
property expression before assigning the enumerated name and entering the body. Empty enumeration
skips both expressions.

Synchronous top-level `for-of` uses the iterator protocol. A lexical head shadows outer bindings
while evaluating the iterable and has fresh cells for each value. A `var` head shares the module
binding. Identifier and member assignment targets are evaluated after each iterator step.
An early exit closes an unfinished iterator. The footprint checker follows live arrays, primitive
strings (one code point per step) and local iterator objects. It caches `next` on acquisition,
reads `done` before `value`, and looks up `return` on early exit. Cleanup writes survive even if
the body threw. In that case the original throw wins over a cleanup throw. `for await` remains unsupported.

Flat assignment patterns in either loop can write existing module identifiers. Array targets
use iterator assignment, including elisions. Nonempty object patterns read static fields in
order. Nested targets, defaults and rest in assignment heads stay on the opaque path.

For classical `for`, `for-in` and `for-of`, a direct `var` declaration in the body block shares a module
binding across iterations. The binding exists even when there are no keys. As in standalone
blocks, nested `var` declarations, destructuring and initializers that infer a function or class
name stay on the opaque path.

A modeled `for-in` loop snapshots ordered enumerable names along the prototype chain, including shadowing
by non-enumerable keys. The checker tracks the runtime's revision watches on every visited object.
A changed revision before the next key prevents a summary, even if the original keys were restored.

### Property reads and binding

An own data property supplies its value. Otherwise the checker follows the prototype chain, recording each
object it visits. A getter runs with the original receiver as `this`. Its reads, writes and possible throw
count toward the summary. This includes the built-in `RegExp.prototype.source` getter: its body reads
the receiver's matcher data with the runtime's slot operation. An own property or replacement accessor
still wins at lookup. The same lookup tracks property presence for `in` and method lookup for `instanceof`.
A call of the built-in `Object.defineProperty` checks descriptor fields in order. For each field the
checker uses one verified lookup for both presence and value. It runs inherited getters with the
descriptor as receiver and looks up the next field after any getter effects.
The runtime checks each accessor for callability as it reads it. Only after both reads does it reject
a mixture of data and accessor fields. The checker shares the runtime's classification into generic,
data and accessor descriptors. A generic update preserves the existing property kind; an explicit
`undefined` counts as a supplied field. The checker tracks successful writes to local objects with
boolean flags and declines unsupported conversions and realm-dependent errors.
For a resolved `Object.defineProperties` on modeled objects, the checker snapshots the source's own keys.
It checks each current own property's enumerability and converts its descriptor in key order. Only after
all conversions succeed does it define the properties in that same order, bypassing inherited setters.
A conversion throw leaves getter effects but installs no definitions. A later rejected definition can
leave earlier writes in place; the checker declines the summary when the error depends on the realm.
Strict `delete` inspects the own descriptor without calling a getter. Logical assignment reads its reference
once and follows the right-hand side and write only if the operator requires them. An extensible ordinary
receiver can shadow an inherited writable data property. Assignment creates a writable, enumerable,
configurable property on the receiver and leaves the prototype unchanged. A complete lookup miss can also
create a property. For canonical numeric strings, a bounded walk first rules out a typed array that
would absorb the write. Numeric references use the runtime's number-to-string conversion.
For arrays, the checker uses the runtime's index update: writing beyond the last element grows
`length` without filling skipped indices. An explicit write to `length` still prevents a summary.
For an ordinary receiver, an own or inherited local setter can also handle a numeric string key
such as `"0"`, even when the receiver is non-extensible. A direct write to an invalid typed-array
index still converts the assigned value and can throw, but does not edit the backing store.
In-bounds backing writes and lookups through typed arrays remain unsupported.
The setter receives the original receiver as `this` and the
assigned value as its argument. The checker tracks its effects, including writes before a throw.
On success the assignment yields the assigned value without replacing the accessor or creating a
data property. A getter-only descriptor blocks assignment even if a setter exists farther up the
chain. For read-only data, missing setters and attempts to create properties on non-extensible
objects, the checker tracks the strict assignment TypeError and preserves preceding effects.
A setter call it cannot follow still prevents a summary.

Object patterns read each property in order, evaluating defaults only for `undefined`. Object spread checks
enumerability again before reading each key: a previous getter can have changed it. Array patterns and
spread follow the native iterator, checking its method and cached `next`, reading the live length and elements,
and checking `return` on early close. Host iterators, proxies and calls the checker cannot follow still stop it.

### Classes

A local `new` follows the constructor and instance fields, passing the original `new.target` through
`super` calls. A parent can return a different receiver for the derived fields. Static fields and blocks
run at class definition time. All these operations contribute their reads and writes to the enclosing
statement, including writes to captured bindings.

Array bindings, array destructuring assignments and spreads share the machine's iterator operations. The checker
follows native array and string iteration when it can verify the methods and data reads. In `[box[key()]] = items`, it
evaluates the target before advancing the iterator. A throw from the target or the write closes a live iterator;
a throw from the step itself does not. The assignment returns `items`.

### Allocation

Each statement allocates in its own region, so an object has the same address in both orders. No renaming of addresses
is needed.

## Host promises

A spec's [`host` section](README.md#host-section) can give the answer to a read such as the global `Object` or
`typeof window` **at entry**. The [linked prefix proof](../checker/Footprint/Known.lean) may use that answer only
while it proves the host state still equals its initial state. The first statement without a summary ends that
proof, even if the statement only writes an unrelated property. Later independent local moves can still succeed.
The verdict lists the promises in `hostPromises`. `hostPromisesUsed` says whether the proof needed any.
[Promise list](README.md#host-promises)

The [reference run](../corejs/HostContract/Premises.lean) starts with the same observations. It can execute
writes to standard writable data properties using the descriptors in the ECMAScript realm table. For example,
after `const saved = Array; Array = 12345;`, a fresh `Array` or `globalThis.Array` reads the number, and
`typeof Array` returns `"number"`. The saved value still calls the original constructor. A write through an
alias survives a throw, and restoring the original value does not change a reference saved in the meantime.
If the run cannot model a write to one of these slots, it stops.

With `builtins: [ecmascript]`, the checker can resolve `Object.hasOwn` and `Array.isArray` to standard functions.
When the left operand of `||` or `&&` resolves to a known intrinsic function, it is truthy: `||` skips the fallback
and `&&` evaluates the right operand. This uses the value that the read returned. A matching property name alone
proves nothing after a write. Opaque host values, including `document.all`, still stop this check.

The model holds built-in objects such as `Object.prototype` in memory with their standard content. Only `ecmascript`
leads a program to one of them, and it promises that content too. An unknown statement can change them, so the checker
forgets them there. If a promise was given, the verdict [warns](README.md#host-promises) which statement that is.

For a declared `root_url`, literal `import()` requests using a local `file:` URL also reserve their physical path.
This includes percent-escaped spellings of the localhost authority. Node resolves a slashless path such as
`file:lazy.mjs` from the filesystem root.
Query strings and fragments distinguish module instances but cannot make a file available as a split target.

## Refusals

For an authored move, each [selector search](../docs/selector_resolution.md) has one work budget. It covers
candidate statements and declarators, nested list alignments and floating-item probes. Backtracking restores
identifier bindings but never refunds work. Exhaustion refuses the search, since a partial list of matches could
make an ambiguous selector appear unique.

An anonymous statement claim occupies one place in each match. The checker identifies it by chunk, module,
selector position and its ordinal among the module's claims. Only named targets can resolve a binding reference.

After checking the resolved layout, the CLI enforces the optional
[import depth limit](README.md#import-depth) on the final graph. This host stack limit is outside the proof.

The [rename check](../checker/Graph/Rename.lean) tests the proposed name in the lexical environment of
each module reference, including writes, references in parameter defaults and references to a class
declaration's inner name. A sibling scope cannot capture a reference. For a hoisted `var`, an
intervening lexical declaration can also make the new declaration invalid.

Before publication, the check rejects a module `var` whose declaration
writes a catch parameter. In `catch (x) { var x = 5; }`, the declaration belongs to the module but
`ResolveBinding` finds the catch parameter for the write. Renaming only the declaration redirects that write.
This also applies to destructuring and `for-in`/`for-of` heads. A bare `var x;` performs no write.

A refusal means that the checker cannot prove the orders equal. They may still be equal.
[`Refusal`](../checker/Compare/Refusal.lean) says how the programs could differ:

| `why`     | Meaning                                                                       |
| --------- | ----------------------------------------------------------------------------- |
| `order`   | Two unknown statements would run in a different order.                        |
| `memory`  | An unknown statement would see different memory, or the final memory differs. |
| `lost`    | The comparison needs content that an unknown statement may have changed.      |
| `throws`  | The orders do not throw the same error at the same point.                     |
| `scope`   | The programs do not run the same statements in the same scopes.               |
| `exports` | The entry exports other names or other cells.                                 |
| `work`    | The checker's own bound on work ran out.                                      |

The verdict puts this in `refusal.scheduleFailure`: `why`, `binding`, the two `swapped` statements, and for `original` and
`candidate` the statement reached on each side. `onlyOriginal` and `onlyCandidate` list the statements that one
order has already run. `units` maps every ID to its source, and `candidateOrder` is the whole order that was checked.

For each stop, the checker runs the statement once to help explain the refusal. If this probe encounters
an unknown operation, `probe.reason` describes it. `probe.hostPromises` is true when the probe can consult
the spec's promised reads and `typeof` answers. After an unknown effect may have changed the host, the
checker and probe both stop using those answers. Within one statement, the probe stops at a call to
the host before consulting any later answers. If the probe finds no specific unknown operation,
the stop has `obstacle: "unsummarized"` instead. A probe can stop **after** the orders already disagree:
look at `why` and `swapped` first and use `missingHostLines` for possible additions to the spec.

When the diagnostic run of a statement reaches a local [evaluation budget](STARTUP.md#evaluation-budgets),
the corresponding stop also has `resource`. The stop's `unit` identifies the source site in `units`.
This explains the obstacle; it does not change the comparison's `why`. In particular, `work`
is reserved for the checker's own bound. The [reference run](STARTUP.md#reference-run) uses the same
resource details when a local limit prevents a startup certificate.

What to do about one:

- Keep the moved statement on its side of the statement it cannot pass. Importing modules in the order in which their
  code appeared in the bundle removes most crossings. Leftover code also belongs in its original place, not at the end.
- If the obstacle is a host read, the refusal may name the lines of the
  [`host` section](README.md#host-section) that answer it, also in `missingHostLines`. The checker found the smallest
  addition of `builtins` and `globals.X: absent` (for `typeof X`) under which it can follow the original order to that
  statement. It does not know whether they are true of your host. The move can still be refused for another reason.
  [Test](tests/selectors/host_section_test.mjs)
- If the obstacle is a call or an unsupported construct, see [the steps not built yet](../plans/checker_steps.md).

## Where the code is

| Part                                  | Code                                                     |
| ------------------------------------- | -------------------------------------------------------- |
| Comparison of whole programs          | [`checker/Compare/`](../checker/Compare/)                |
| Summary of one statement              | [`checker/Footprint/`](../checker/Footprint/)            |
| Graph moves, readback, startup        | [`Transition.lean`](../checker/Graph/Transition.lean)    |
| Refusal in the verdict                | [`Schedule/Report.lean`](../checker/Refusal/Report.lean) |
| Accepted and refused pairs, explained | [`OrdersTest.lean`](../checker/Compare/OrdersTest.lean)  |

To let the checker follow a new kind of statement, extend the
[interpreter](../checker/Footprint/Interpreter.lean). It must return a summary with its proof. The
comparison needs no change.

## Limits by design

- **The whole memory is compared,** including objects that nothing can reach any more. A temporary object therefore
  cannot cross an unknown call, although no code could tell.
- **Finite public clients.** After normal startup and its job drain, the
  [client theorem](../checker/Graph/Client.lean) applies to the reinstalled output.
  Checked resolution rejects repeated public names. Permuting the remaining name–cell
  pairs preserves every lookup, including misses and aliases. From exactly the same
  state, the same sequence of live reads, saved references, calls, catches, queued
  reads and explicit job drains therefore gives exactly the same CoreJS result.
  This does not cover arbitrary browser clients or private module imports.
  [Later calls](../plans/checker_steps.md#later-calls)
