# Code Style Guide

Repository-wide rules; package-specific elaborations go in that package's AGENTS.md.

## Instruction files

| File      | Holds                                                        |
| --------- | ------------------------------------------------------------ |
| README.md | What it is, setup, how to run. Lean: it is transcluded.      |
| AGENTS.md | `@README.md` (if one exists), then agent-only prescriptions. |
| CLAUDE.md | Exactly `@AGENTS.md`.                                        |
| STYLE.md  | Cross-package style rules (never in a package AGENTS.md).    |

Deep reference goes in `docs/` behind links. A nested AGENTS.md states only what its parents don't. `@path` transclusion stands alone on its line; transclude only what every reader of the host file needs.

## General

**Correct, then short.** Every line does work.

**Claim only what you observed, end to end.** Never call a change a "fix" (commit, PR, doc, comment, status) unless you watched the reported failure stop happening under the conditions it was reported. Verified preconditions (config renders, component starts, a check is green) make a **candidate fix**: say what you observed and that the real behavior wasn't run. Same for "works", "resolved", "passing".

- **Async:** one `asyncio.run(async_main(...))` at the top of `main()`.
- **`main()` returns `None`** and raises on failure — no `return 1`/`sys.exit(main())`. Where an exit code is a contract (shell gate, git driver, linter convention), `raise SystemExit(n)` where it's decided and name the caller that reads it.
- **No code blobs >~5 lines in YAML/JSON**; put them in native files mounted via `configMapGenerator`/`ConfigMap`.
- **In-function imports** only to break a proven cycle, with a comment naming it.
- **Nullability:** optional means a defined absent state; absence is `None`, never `""`/`[]`. Fields are required or `| None = None`.
- **No footgun defaults:** require a parameter every correct production caller must supply; a default must be a valid omission.
- **Explicit policy:** configure independent policy decisions at their owning callsite. Do not infer authentication, trust, retry, placement, or lifecycle policy from incidental names, paths, unrelated fields, or ambient environment. Hidden coupling makes routine edits and refactors hard to review safely: changing a path or setting can unexpectedly change another policy, and callers accumulate dependencies on those undocumented meanings. Helpers consume explicit decisions; mechanical derivation is fine. A deliberately named preset may bundle related decisions when its name and contract expose the bundle.
- **Configuration consistency:** validate related settings together. Reject partial or contradictory configuration; do not silently discard supplied settings or interpret an incomplete feature configuration as disabled.
- **Certificate trust:** proxy configuration selects routing, not certificate trust. Use the established CA/trust mechanism and keep certificate verification enabled.
- **Every field needs a reader.** Delete write-only fields; provenance goes in `#` comments, not `note:` fields.
- **No dead code:** delete what no live path (shipped binary, image entrypoint, workflow, deployed generator, API a dependent repo imports) can actually call, in the change that orphans it. Tests don't make code live; test support is live for its tests. Exceptions: code staged for a named caller landing next; spikes under `x/`. Non-atomic removals get a tombstone.
- **No redundant derived fields** (a list plus its `len()`).
- **No aliasing:** no import renames, convenience re-exports, fixture re-assignment — except public `__init__.py` API or collision avoidance, with a comment. Import from the defining module.
- **Reuse before minting:** search for an existing helper/type/mechanism; dedupe near-duplicates into it.
- **`typing.Protocol`** only to break a proven cycle or for genuinely structural metaprogramming; otherwise name the concrete type or union.
- **No `getattr`/`hasattr`/`setattr` probing** unless justified in a comment; tests assert attributes directly.
- **Exceptions:**
  - No silent fallbacks: no broad `except` swallowing, no empty defaults on parse/IO errors. Broad catch only for cleanup-then-`raise`.
  - Where a fallback is correct (best-effort cache, optional prefill, UI degradation), log the exception at `warning`/`error` unless it surfaces elsewhere.
  - Validation raises; never returns error lists.
  - Let exceptions reach the single boundary (CLI wrapper, middleware, FastMCP handler). Catch only to transform, add context, or handle. No "invalid file" restatements of parser/IO errors.
  - A wrapping exception keeps what the original carried that a reader acts on (status code, errno, path), adds context, and claims nothing the original didn't.
  - Not control flow: check foreseeable states first instead of catching and parsing the fault.
- **Concise code:** inline single-use subexpressions and variables; no no-op short-circuits.
- **Strict data mapping:** invalid enum/typed input raises early, never `continue`. **Deviation:** where the writer may be a newer release of this system (our own stored data, payloads between replicas in a rolling deploy), decode unknown values to a **named** unknown variant every consumer dispatches on (never `None`, a nearby member, or a skip), and a writer of a new value waits a release unless ignoring it is correct. See <haku/console/README.md> § Vocabularies across a roll.
- **Parallel change (expand–migrate–contract)** stages incompatible interface or data changes: add support for old and new forms, move callers/writers and migrate existing data, then remove old support when no live caller, stored row, or supported rollback needs it. The app's [compatibility cut](README.md#compatibility) ends rollback support. Haku's required-field case constrains old writers; see <haku/console/README.md> § Vocabularies across a roll.
- **Invalid states unrepresentable:** a union of variant types, not flag+optional combos; dispatch with `isinstance`, not discriminator strings (except in Mako/Jinja templates).
- **Naming:** functions are verbs (`record_admission`) unless convention says otherwise (properties, framework hooks); classes are the singular noun an instance is (`SessionStore`).
- **Owned resources are context managers**, scoped with `with`/`async with`/`ExitStack`, never `finally: x.close()`. Keep a public `close()` only where callers end the lifetime early.
- **One concept, one name** across Pydantic model, ORM class and table; a role suffix (`…Row`, `…Body`) only where two representations share a namespace, defined on the class, never via per-import aliases.
- **Directory is the namespace:** `grants/kubernetes/models.py` defines `Grant`, not `KubernetesGrant`; the class a module exists for takes the module's name (`whatever_client.py` → `WhateverClient`). On cross-package collision, module-qualify or alias with a comment; shared primitives (`HttpMethod`) live in a shared home; a class name that's a published schema key changes only as a coordinated wire change.
- **Identifiers carry their type** (`UUID` end to end, converted by boundary adapters); keep `str` only where a str-typed library surface can't be adapted.
- **Typed concurrency messages:** dataclasses/models, never `dict[str, T]`.
- **`@dataclass` internally, Pydantic at boundaries** (serialization, validation, schema).
- **Pydantic:** attribute access; parse dicts at the boundary; `dict.get` only for untyped external payloads; construct models in tests, never `Mock()` one; `model_dump()` only at I/O. Per-field docs via `Field(description=...)`. Prefer `Model.model_validate` over `TypeAdapter`.
- **Keyword arguments** when arguments are known.
- **Enums:** `EnumClass.VALUE`, no `.value` in f-strings; a vocabulary used more than once is a `StrEnum`, not repeated `Literal` unions (unless an external API dictates).
- **Compact CLI output**: merge related info onto one line.
- **`f"{x=}"`** in error/log strings.
- **Logging:** module-level `logger = logging.getLogger(__name__)` only.
- **No string forward references**; restructure, or `if TYPE_CHECKING:` for cross-module cycles; no `model_rebuild()`.
- **No `__init__.py`** unless exposing API/configuring the namespace (Bazel generates stubs); no `__all__` without need.
- **No grab-bag modules** (`utils.py`, `core.py`, `constants.py`); organize by domain. Flatten subdirectories with <3 files.
- **Sets for unordered collections;** Pydantic fields typed `collections.abc.Set[T]`.
- **Use the library:** `tenacity` for retry/backoff; `more_itertools` (`one()` when >1 is a bug, `first()` otherwise); `itertools.batched`.

## Tombstones

A non-atomic removal leaves a marker naming what to remove and a verifiable gate:

```python
# CLEANUP(added 2026-03-22): Remove field once all props clients are on ≥v2.3
#   (commit abc123 drops the last reader).
old_field: str | None = None
```

The date is when it was added, never a deadline. The gate is a date, version, tracked change, or last-reader check — never "when safe". Delete it once met. Cross-cutting cleanup goes in `TODO.md`.

## SQLAlchemy

- ORM over raw SQL, except DB-specific features (window functions, recursive CTEs, LATERAL), measured performance, admin DDL, or markedly better readability.
- **Store facts, derive state:** never store a status computable from stored facts (`revoked_at`, `valid_until`) unless for a measured query cost, stated where it happens.

## Go

One library per job. An unlisted job reuses what other Go services import before adding a library, and adds its row.

| Job        | Use                                                                                                                                                            |
| ---------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Logging    | `log/slog` JSON on stderr; controller-runtime via `ctrl.SetLogger(logr.FromSlogHandler(...))`. Agentplane runner uses `zap` directly because COSI requires it. |
| Settings   | Agentplane services: a `config.proto` loaded by `agentplane/protosettings`. Elsewhere `yaml.v3` with `KnownFields(true)` for required files.                   |
| HTTP       | Stdlib `net/http`; no router.                                                                                                                                  |
| OpenAPI    | `danielgtaylor/huma/v2` with the `humago` adapter over `net/http.ServeMux` for typed app routes.                                                               |
| Tests      | Stdlib `testing`.                                                                                                                                              |
| PostgreSQL | `lib/pq`, `goose` migrations.                                                                                                                                  |
| UUIDs      | `google/uuid`.                                                                                                                                                 |
| YAML       | `gopkg.in/yaml.v3`.                                                                                                                                            |
| Retry      | `sethvargo/go-retry`; callers own error classification and progress resets.                                                                                    |
| D-Bus      | `coreos/go-systemd/v22/dbus` for systemd; `godbus/dbus/v5` for generic D-Bus.                                                                                  |
| GitHub     | `google/go-github` (REST) with `bradleyfalzon/ghinstallation` (App JWTs, installation tokens).                                                                 |
| Schemas    | `invopop/jsonschema` for Go type reflection; `santhosh-tekuri/jsonschema/v6` for validation, with an explicit loader (the default reads local files).          |
| Rate limit | `x/time/rate`; `rate.Sometimes` for rate-limited logging.                                                                                                      |
| TTL cache  | `apimachinery/pkg/util/cache.Expiring`; `x/sync/singleflight` shares a lookup between callers.                                                                 |
| Sets       | `apimachinery/pkg/util/sets`.                                                                                                                                  |
| Casefold   | `x/text/cases.Fold`.                                                                                                                                           |

## Build System (Bazel)

### Patches to dependencies

Put a Bazel-applied patch at `third_party/<module or crate>/<change>.patch`, grouped by what it patches. A nested Bazel
module keeps its patches inside its own directory. Exception: <devinfra/skills/reverse_engineer/examples/garble_hash_fix.patch> stays beside the skill
it illustrates.

### Gazelle

Gazelle owns Python `py_library`/`py_test` rules (<devinfra/docs/gazelle.md>).

- One `py_library` per `.py` file, named its module stem; rules cover only own-package files.
- `py_binary` is hand-written, named `<stem>_bin` (`<stem>_image_bin` if an aspect image twin holds `_bin`), with `main_module` and no `srcs`; the library holds all deps.
- Test-only is per package: a test-support umbrella (`testing/`, `e2e/`, `agentplane/system_tests/`) uses `package(default_testonly = True)`; other packages hold production code plus `test_*.py`/`*_test.py` targets. Shared test libraries go in `conftest.py` or an umbrella.
- `testing/` holds fakes, builders, fixtures, matchers — never tests of production code (those sit beside the code, or in `e2e/`/`system_tests/`). `testing/test_x.py` tests only `testing/x.py`.
- `test_*.py`/`*_test.py` names are for test targets only; a non-test file whose name is an external contract gets `# gazelle:exclude`.
- Hand-run demos/probes are `demo_<what>` (any language), beside their subject or under `x/`, in no test target. Promote to a test or production code if it earns it.
- Never list `conftest.py` in `py_test.srcs` (the plugin wires the conftest chain).
- Runtime deps the scan can't see: `# gazelle:include_dep` in the `.py`, or `# keep: <reason>` on the dep.

### TypeScript

Build `.ts`/`.tsx` with one `ts_library` (`//devinfra/js:ts_library.bzl`) per module, `tsconfig` naming the package tree's shared `ts_config`.

- Bundlers take emitted `.js` (entry `main.js`). Every spec is a `vitest_test` (`//devinfra/js:vitest.bzl`; per-frontend wrapper `<frontend>/vitest.bzl`) run alone like any test. One `vitest_config` per package generates the config — never hand-write `vitest.config.*`; end the BUILD with `check_vitest_specs()`.
- Never `js_library` for `.ts`/`.tsx` and never a whole-project `tsc_test` (files slip through unchecked). `js_library` is for `.js`/`.mjs` and generated declarations.
- **Generated model types:** emit named types from the generator and import them directly from the generated module. Don't maintain schema lookup aliases or type-forwarding rosters in API clients; handwritten aliases should express meaningful projections or UI concepts.
- **Gotchas:** generated `.ts` needs compiling (macros emitting TS take a `tsconfig`); every `.tsx` needs `//:node_modules/@types/react` (TS2742); whole-program tools (type-aware ESLint) need a `filegroup` of sources with `no_copy_to_bin`.

### Runfiles

For Python runfiles, use `rules_python`'s `Runfiles` API directly. For this repository's own data, resolve `ducktape/<repository-relative-path>` in the caller's context; `_main` names the root module of the build, which can be a different repository. Pass Bazel-generated `$(rlocationpath ...)` values unchanged to the resolver. Pass runfiles paths directly to APIs that accept path-like objects, including `subprocess`. Convert a runfiles path with `Path(str(path))` before using the resolved file's parent or performing ordinary filesystem-relative path operations: `Runfiles.root()` returns a runfiles-aware path, and `Path(path)` alone retains its unresolved logical path.

Reuse a `Runfiles` instance for related lookups within an operation: `CreateOrRaise()` creates a new instance and can reread the runfiles manifest. Introduce shared caching only when evidence warrants it. In pytest suites with repeated lookups, use the session-scoped `runfiles` fixture from `//:conftest` and call `.root()` in the consuming test module.

### System CA certificates in distroless images

`rules_distroless` ships no CA bundle: add `//third_party/debian_slim:cacerts` to the `oci_image` `tars`, never assemble one at runtime. Per-client details: <docs/distroless_ca_certificates.md>.

## Testing

- **Admission: add a test only when some plausible wrong edit would fail it and nothing lower or higher already catches that edit.** Refactors and moves, renames, value and configuration edits, manifest and generated-output changes covered by a snapshot or validator, dependency bumps, deletions, and docs need no new test. A bug fix adds one regression test at the highest level that reproduces the bug. The PR description names, for each added test, the wrong edit it catches; delete a test that cannot name one.
  - **Verify by diff:** verify a text edit (copy, prompts, messages, docs), rename, value change, or removal by reading the diff and running the existing suite. Never assert that old text is gone or new text is present. Update an existing test only when it breaks; delete it when it pinned only the text. Exception: text that is itself a contract (a program parses it, an outside protocol holds it, legal or safety wording).
- `a/b/c.py` → `a/b/test_c.py`; cross-module tests get descriptive names.
- Shared fixtures in `conftest.py`; never import fixtures into `test_*.py` (F811), import them in the nearest `conftest.py`.
- **A conftest reaches every test beneath it**, its imports and Bazel deps included (gazelle wires the conftest chain
  into each `py_test`). Register an expensive fixture there only when the tests beneath use it. Expensive means a whole
  service or another subsystem, a browser, an external binary, or a container or VM image. Otherwise register it per
  module with `pytest_plugins = ("<module>",)` and `# gazelle:include_dep //<target>`, or give its users a
  subdirectory with its own conftest. Cheap helpers may be shared widely.
- Assertions in tests, setup in fixtures. Update tests in the same change as the code.
- **Test-only values** (names, hosts, URLs, paths) are unmistakably fake, never production identifiers. A test of the actual production config may assert a literal production value only when an outside system holds it, naming that consumer.
- **Code is not its deployment:** a code test never reads cluster manifests or synthesizes the cluster chart. A test beside the manifests may parse them with the code's model, but not exercise the code's behavior on them (<cluster/cdk8s/AGENTS.md>).
- **Use the real platform** in the test runner; mock only test-specific behavior or genuine external boundaries.
- **Test behavior, not structure:** assert observable behavior, public contracts, schemas, invariants. Never inspect source text, pin method identity, or test style/structure (decorators, imports, signatures, "flaw stays fixed") — prevent flaws via design, lint, or a comment. Exceptions: structure that is itself a contract (published schema, public API), the only way to hold a security boundary, an analyzer test, or a rare "importing `x` doesn't import heavy `y`".
- **Benchmarks:** Put benchmarks and tests whose purpose is to measure or guard performance, resource use, or scalability on large or complex inputs in dedicated Bazel targets tagged `manual` and `bench`. `manual` excludes them from routine CI; `bench` groups them for explicit runs. If a component has more than one such target, put them in a `bench/` package. Document when to run them; the tags do not schedule a run. Classify by purpose, not runtime: a feature correctness test remains in CI even if it needs a large input or expensive setup. Split mixed targets without dropping unique assertions. Run an opt-in target by its explicit label without `--config=ci`, which filters `manual` tests.
- **Assert structured results, not wording** (prompt text, UI copy, errors, logs): assert the type/code/enum/state/field. Lint-required `match=` stays. Text is asserted only when a program parses it, an external protocol fixes it, it's legal/safety text, a model verifies the prompt end to end, the test is that a log was emitted, or a UI test checks a narrow user-visible snippet. Delete tests that only show a prompt says X; document intent at the template.
- **No change detectors:** each expectation encodes a durable rule. Copying a file's values/roster into assertions (or a fixture) is not coverage. Relations within or across files (a path names a mounted file; a Service targets a declared port), schemas and runtime behavior are. A **contract pin** is an exact test assertion deliberately protecting an external contract or security boundary, rather than detecting source edits. Exact wire pins are only for a named external contract or consumer; other security-boundary pins need no external consumer. Don't pin an API to an exact route list unless a security boundary requires a closed world. Generated-output snapshots run the generator and compare; no second test reads the committed file. Never compute expected values with the code under test or a copy.
- **What must break for this to fail?** Delete tests of library basics (pydantic parsing, StrEnum equality, yaml round-trip), tests restating declarations or what mypy guarantees, and assertions that can't fail. Keep our own logic (validators, clamps), published schemas, and smoke tests of otherwise unexercised paths (saying so). Bulk is the cost multiplier; a cheap one-liner may stay.
  - Parametrize over representative inputs instead of a case per input on the same path; drop assertions implied by stronger ones and tests duplicated at the same level. Distinct boundaries, branches and error paths stay, as do positive anchors that keep negatives non-vacuous.
  - **Library spikes** pinning a non-obvious working usage stay, labelled as such unless local context (README, `x/`) says so.
  - **External protocols** we don't control: tests feeding real observed payloads stay; name the source.
  - A change detector guarding a constraint that can only break at one declaration → replace with a comment at the declaration. A relation to a second live artifact stays a test.
  - **Multi-site agreement:** prefer one generator for all sites (no test), then an integration test, then a test parsing both sites, then sync comments at every site.
  - **Pin defaults where they act:** assert resulting behavior or the boundary artifact's literal values, not `default == same constant`.
  - **Removed stays removed:** delete a feature's tests with it; don't retain tests whose only assertion is absence of a deleted route, schema entry, field, or config option. Use a tombstone when future action is still needed. Keep negative tests for current auth/authz/approval boundaries, supported 404/error behavior, data/no-secret invariants, and negative outcome behavior.
  - **Regression tests** fail on pre-fix code (PR says so) or aren't called regression tests; delete one that passes pre-fix or whose premise is gone.
- No lint ignores or per-line silencing without approval.
- `pre-commit run --all-files` over individual tools.
- `textwrap.dedent` for inline multiline strings.

### Frontend specs (vitest)

- A spec is `<module>.test.ts[x]` beside its module.
- Environment `node` unless the spec needs a DOM: first line `// @vitest-environment happy-dom`, with `//:node_modules/happy-dom` in the config's `data`.
- `jsdom` only for a spec that fails under happy-dom: add it to `data`, explain the cause under the pragma, and add a `CLEANUP` tombstone whose gate ends the exception.
- `@vitest/eslint-plugin` recommended rules are errors (`.only`, `.skip`, no `expect`, unawaited async matchers fail the build); `valid-expect` allows the second message argument.

### Waiting

**Never sleep a fixed duration; wait for the condition** (Playwright `wait_for_selector`/`wait_for_function`/`wait_for_load_state("networkidle")`; `wait_for_stable` from <testing/frontend_visual/page_capture.py> for finished rendering). If an app-internal condition has nothing to wait on, expose a flag/attribute/event. In tests, assert ordering, not elapsed time.

**Gotcha:** never await `document.getAnimations()` in visual tests — `DISABLE_ANIMATIONS_CSS` pauses animations, so `finished` never settles.

### Visual test fixtures

Name each rendered entity after the state it shows (`Suspended thread`; `unnamed-stopped-thread` where the id is the label), never a realistic placeholder. A scenario that changes an entity's state renames it everywhere it renders.

## Documentation

**Delete:** comments restating name/signature/next line; Args/Returns echoing types; trivial class docstrings; changelog or "used to" comments; prose justifying the current code (prior state, why the change was right, rejected alternatives — those go in the commit/PR or, if litigated, a design doc); section banners; counts of adjacent lists; process narration. A transition that needs action is a tombstone.

**Keep:** TODOs near context; non-obvious behavior, invariants, preconditions; why-comments; action at a distance; disambiguation ("container-side path"); test comments naming the edge case. A past state earns a comment only when a future editor must act on it (in-flight migration, binding compatibility or roll-safety constraint).

If deleting it loses no information, delete it. Judge the whole file too: if prose dominates, keep cutting. Then tighten what's left without dropping caveats.

- **Current design and reference docs:** rewrite in place as one coherent statement of current truth; no dated "update", "superseded" or "we used to think" layers. Chronology lives in Git, PRs and issues. Keep a historical fact only as rationale or evidence that constrains future code or operations. Changelogs, ADR logs, incident reports and experiment logs are exempt.
- **Decision records:** a genuinely litigated rejection (looks right, was tried or costed, lost for a non-obvious reason) goes in `<dir>/docs/design.md` as the constraint that killed it. "X rather than Y" earns its clause only if a competent author would actually try Y.
- **Deviations:** when using a standard mechanism with a repo-specific twist, document only the difference, labelled **Deviation:**, with a pointer to the standard. **Gotcha** = surprising behavior that bites.
- Backtick every code-like token in prose.
- Fenced blocks always name a language (`text` for diagrams); separate blocks for separate content; no bare JSON in prose.
- Brace expansion for 2+ suffixed variants: `gitea-{namespace,secrets,db}`.

### Parsimony levels

Keep every important fact, condition, caveat, and pointer. Point straight to artifacts when their paths carry the meaning.

#### Level 15 for repository prose

Default for repo docs, reports, and handoffs. Lead with exact locators. Fragments, familiar shorthand, and arrows are fine. Full meaning recoverable from nearby context and links with a little effort or an agent's help.

#### Level 7 for human-facing material

Use roughly level 7 for explicitly human-facing material. Requested HTML reports (e.g. from the `ci_latency` skill) and dashboard copy qualify. Use short English sentences and exact pointers. A reader familiar with the topic should follow on the first pass.

#### Examples

“When retiring an obsolete workaround, leave at most a one-line warning where the code remains fragile.” → “Retiring obsolete workaround, code still fragile? 1 warning line max beside code.” [README conventions](README.md#conventions)

- **Before** The archive has raw driver output, exact scratch scripts, pod placement/events, and per-run guest-exec, serial, QEMU monitor, and virtiofsd logs.
- **After, level 7** The archive has raw `driver.log`, exact `{guest,run}.sh`, `results/{pod-placement,events}.txt`, and `results/run-{1..5}/{guest-exec,guest-serial,qemu-monitor,virtiofsd}.log`.
- **After, level 15** Archive raw `driver.log`, exact `{guest,run}.sh`, `results/{pod-placement.txt,events.txt,run-{1..5}/}`. [Run archive](agentplane/system_tests/debug/vm_shutdown_stalls/tcg/results/repeated-acpi.tar.gz)
