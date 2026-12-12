# Import guarantees and publication boundaries

An import-preserving split has three proof obligations. It must preserve the resolved CoreJS graph's behavior, preserve the observations available to public clients, and run against the intended modules in the deployed runtime.

## CoreJS graph boundary

The input at this boundary is a finite, already resolved module graph with a
designated entry and ordered imports. The source and output may each contain
multiple module records. A rule claiming this boundary must derive both graphs
from the actual source, the authored ownership and import priority, and the
independently reread output. It must retain the original public export names
and their live cells, including aliases. The operations CLI proves, in every
modeled world that satisfies the host premises, one of three levels (the verdict's
`guarantee`, [`Strength`](../EsmSplit/CoreJS/ThrowEquivalent.lean)):

- `all-outcomes`: equal complete run results at every fuel, `unknown` endings and
  their states included;
- `up-to-stop`: the same normal and throwing endings with their observable state
  (`Preserves`), and when either run stops (`unknown`), the same output, host
  effects and handed heap at the stop (`StopEquivalent`);
- `endings`: `Preserves` only, nothing about runs that stop.

An unsupported or unknown operation does not become proved JavaScript behavior
merely because both sides are unknown: nothing after a stop is claimed. Realistic
runs stop early ([SPEC § Runs that stop](../SPEC.md#acceptance)), so effects after
the first stop are not covered by any level.

The CoreJS model, parser and scope annotations, lowering, and host semantics are
trusted or separately tested as described in [the target theorem and trusted
parts](../SPEC.md#target).

## Public-client contract

Declare the original public entry points, including each supported public
subpath. A conforming transformation must preserve what clients can observe
through those names: export names and aliases, calls, mutation, identity,
side effects before throws, and evaluation order wherever it affects those
observations. Preserve the meaning and identity of existing external
dependencies, and choose fresh names for new modules. This contract includes
observable properties on published values; it does not silently discard
function names, descriptors, source text, or other observations merely because
an implementation or model does not currently cover them.

The Operations flag `--require-callable-source` adds a publication check for
the original source strings of retained callables and their naming syntax.
The checker associates each output with its original executable unit before
restoring display names. Native observations involving computed property keys
or mutable captures also depend on the value and state at execution.
[Callable readback and parser assumptions](../operations/README.md#original-callable-source)

Generated paths are private to this contract. A client that detects, imports,
or enumerates implementation files is outside this client boundary unless
the deployment actually encapsulates those files so that the observation is
unchanged. Privacy here describes the permitted observation boundary; placing
a file on disk does not make it inaccessible. The condition is about what a
client can observe or reach, including through calls and capabilities, not
whether its own AST lacks a particular token or import expression. A checker
may instead certify a specific narrower client, provided it states and proves
that narrower context. Neither the public boundary nor a copied caller
establishes such a theorem by itself.

Public initialization order matters wherever a client can observe it. For example, capturing a public default before a reassignment and capturing it after that reassignment can expose two different functions. Checking a particular caller's observations covers only that caller.

## Deployment realization

A separate deployment obligation connects the graph theorem to a target
runtime. Every admitted public specifier and internal static edge must resolve
to the checked graph with the intended module instances, caching and effects.
Existing external dependencies must resolve with their preserved meaning and
identity. Format selection, package scope, resolution and instance identity
are runtime facts, not consequences of comparing two CoreJS graphs.

The CLI must distinguish checked facts from assumptions and facts guaranteed
by an enclosing bundler or deployer. It must identify the graph and client
context to which its claim applies. Copying a manifest and a caller's bytes
alone does not establish arbitrary Node caller behavior or deployment
realization. A graph receipt is not, by itself, a claim that Node will load it.
