module

import Operations.SelectorSpec

public section

namespace EsmSplit.Approaches.Operations.AuthoredSpec

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def testModule : IO Unit := do
  let moduleYaml := String.intercalate "\n" [
    "comment: >-",
    "  Public metadata remains available to the caller.",
    "note: \"module rationale\"",
    "members:",
    "  - name: ReadableValue",
    "    selector:",
    "      binding: { name: minified, kind: variable_declarator }",
    "source_matches:",
    "  - match: |",
    "      var local = 1;",
    "    bindings:",
    "      - local: local",
    "        name: selectedLocal",
    "  - match: 'register(local);'",
    "    claim_statement: true",
    "    exact: true",
    "    no_reentry_call:",
    "      callback_arguments: [0, 1]",
    "    comment: Registration call.",
    "  - match: 'use(alpha, beta, gamma);'",
    "    bindings: [alpha,",
    "      beta, gamma]",
    "annotations:",
    "  selectedLocal:",
    "    note: author metadata is retained as YAML data",
    "    purity: pure",
    "imports:",
    "  - module: /Helpers/Invoke/",
    "  - chunk: vendor",
    "  - chunk: vendor",
    "    module: /Vendor/Adapter/"]
  let module ← IO.ofExcept (parseModule moduleYaml)
  check (module.members.size == 1) "module did not retain its member selector"
  check (module.members[0]!.name == some "ReadableValue")
    "member export name was not retained"
  check (module.members[0]!.binding.kind == some .variable_declarator)
    "member binding kind was not decoded into its typed variant"
  check (module.sourceMatches.size == 3) "module did not read all source_matches entries"
  check (module.sourceMatches[0]!.matchSource == "var local = 1;\n") "literal selector block scalar changed"
  match module.sourceMatches[0]!.kind with
  | .bindings bindings =>
    check (bindings.toArray == #[.detailed "local" (some "selectedLocal")])
      "source binding mapping was decoded incorrectly"
  | .claimStatement .. => throw (IO.userError "binding selector was decoded as an anonymous claim")
  match module.sourceMatches[1]!.kind with
  | .claimStatement exact noReentryCall comment => do
    check exact "anonymous statement exact flag was not retained"
    check (noReentryCall == some ⟨#[0, 1]⟩) "no_reentry_call callback positions were not read"
    check (comment == some "Registration call.") "anonymous statement comment was not retained"
  | .bindings .. => throw (IO.userError "anonymous claim was decoded as a binding selector")
  match module.sourceMatches[2]!.kind with
  | .bindings bindings =>
    check (bindings.toArray == #[.local "alpha", .local "beta", .local "gamma"])
      "multiline flow bindings were not read in order"
  | .claimStatement .. => throw (IO.userError "binding selector was decoded as an anonymous claim")
  check (module.imports == some #[.module "helpers/invoke", .chunk "vendor",
    .qualified "vendor" "vendor/adapter"])
    "module imports did not retain order, canonical owner paths, and chunk IDs"
  let annotation ← IO.ofExcept (Yaml.find module.annotations "selectedLocal")
  check (annotation != .mapping #[]) "binding annotations were not retained"
  check (module.comment.isSome && module.note == some "module rationale")
    "module metadata was not retained"
  match parseModule "members:\n  - selector:\n      binding: { name: value, kind: variable_declartor }\n" with
  | .error message =>
    check (message.contains "members[].selector.binding.kind")
      s!"unsupported binding kind error omitted its input field: {message}"
    check (message.contains "variable_declartor")
      s!"unsupported binding kind error omitted its value: {message}"
  | .ok _ => throw (IO.userError "unsupported member binding kind was accepted")
  let continued ← IO.ofExcept <| parseModule <| String.intercalate "\n" [
    "note: \"two-line prose",
    "  continues here\"",
    "source_matches:",
    "  - match: const before = 1,",
    "      after = 2;",
    "    bindings:",
    "      - after"]
  check (continued.note == some "two-line prose continues here")
    "multiline quoted module metadata was not folded"
  check (continued.sourceMatches[0]!.matchSource == "const before = 1, after = 2;")
    "multiline plain source selector was not folded"
  let emptyCollections ← IO.ofExcept <| parseModule "members:\nsource_matches:\n"
  check (emptyCollections.members.isEmpty && emptyCollections.sourceMatches.isEmpty)
    "empty authored module collections were not accepted"

private def testMultilineFlow : IO Unit := do
  let parsed ← IO.ofExcept <| Yaml.parse <| String.intercalate "\n" [
    "values: [",
    "  alpha, # comment outside a quoted scalar",
    "  \"beta",
    "    # hash inside double quotes\",",
    "  'it''s",
    "    # hash inside single quotes',",
    "  \"line one",
    "",
    "    line two\",",
    "  {label: \"gamma, # nested quoted data\", nested: [one,",
    "    two]},",
    "  final",
    "]"]
  let values ← IO.ofExcept <| Yaml.find parsed "values"
  check (values == .sequence #[
    .scalar "alpha",
    .scalar "beta # hash inside double quotes",
    .scalar "it's # hash inside single quotes",
    .scalar "line one\nline two",
    .mapping #[
      ("label", .scalar "gamma, # nested quoted data"),
      ("nested", .sequence #[.scalar "one", .scalar "two"])],
    .scalar "final"])
    "multiline flow comments, quoted scalars, or nested collections parsed incorrectly"
  let root ← IO.ofExcept <| Yaml.parse "[alpha,\n  beta]"
  check (root == .sequence #[.scalar "alpha", .scalar "beta"])
    "a root-level multiline flow sequence was not parsed"
  let sequenceItem ← IO.ofExcept <| Yaml.parse "values:\n  - [alpha,\n    beta]\n"
  let items ← IO.ofExcept <| Yaml.find sequenceItem "values"
  check (items == .sequence #[.sequence #[.scalar "alpha", .scalar "beta"]])
    "a multiline flow collection in a block sequence item was not parsed"

private def testConfig : IO Unit := do
  let asciiOnly ← IO.ofExcept <| canonicalModulePath "/Ä/Widgets/"
  check (asciiOnly == "Ä/widgets") "module paths did not use ASCII-only lowercasing and slash trimming"
  match canonicalModulePath "bad\\path" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted a backslash in a logical module path")
  let configYaml := String.intercalate "\n" [
    "main_chunk_id: static/app",
    "module_roots:",
    "  chunks/entry: static/app",
    "  chunks/vendor: vendor",
    "inputs: { root: snapshot, js_list_path: extracted/js-files.txt }",
    "unassigned_mode:",
    "  static/app: { kind: inline_in_entry }",
    "import_order:",
    "  static/app: [/Modules/Runtime/, Modules/Helpers]",
    "chunk_imports:",
    "  static/app:",
    "    - {chunk: vendor, module: /Helpers/Invoke/}",
    "    - {chunk: vendor}",
    "    - {module: Modules/Runtime}",
    "  empty: []",
    "host_behavior:",
    "  reentry_free_builtin_modules: [buffer, path]",
    "  note: retained config metadata",
    "program_premises:",
    "  intrinsics_never_written:",
    "    families:",
    "      [function, object]"]
  let config ← IO.ofExcept (parseAuthoringConfig configYaml)
  check (config.mainChunkId == "static/app") "main_chunk_id was not read"
  check (config.moduleRoots == #[("chunks/entry", "static/app"), ("chunks/vendor", "vendor")])
    "module_roots chunk mapping was not read in authoring order"
  check (config.importOrder == #[("static/app", #["modules/runtime", "modules/helpers"])])
    "authored import_order paths were not canonicalized in order"
  check (config.chunkImports == #[
    ("static/app", #[.qualified "vendor" "helpers/invoke", .chunk "vendor", .module "modules/runtime"]),
    ("empty", #[])])
    "chunk_imports did not preserve order, qualification, and explicit empty lists"
  let generatedConfig ← IO.ofExcept <| parseAuthoringConfig <| String.intercalate "\n" [
    "main_chunk_id: main",
    "inputs: { root: extracted, js_list_path: extracted/js-files.txt }",
    "unassigned_mode: { main: { kind: inline_in_entry } }",
    "import_order:",
    "  editor:",
    "  - Packages/Excalidraw/Colors",
    "  - packages/math/vector",
    "  main:",
    "  - vendor/jotai/esm/vanilla"]
  check (generatedConfig.importOrder == #[
    ("editor", #["packages/excalidraw/colors", "packages/math/vector"]),
    ("main", #["vendor/jotai/esm/vanilla"])])
    "indentless import_order sequences from the generated config were not read"
  check (config.inputs != .mapping #[] && config.unassignedMode != .mapping #[])
    "inputs and unassigned mode were not retained"
  let host ← IO.ofExcept (Yaml.find (.mapping config.metadata) "host_behavior")
  check (host != .mapping #[]) "unrelated config metadata was dropped"
  let defaultRootsYaml := String.intercalate "\n" [
    "main_chunk_id: main",
    "inputs: { root: snapshot, js_list_path: chunks.txt }",
    "unassigned_mode: {}"]
  let defaultRoots ← IO.ofExcept <| parseAuthoringConfig defaultRootsYaml
  check (defaultRoots.moduleRoots == #[("", "main")]) "omitted module_roots default changed"
  let emptyRoots ← IO.ofExcept <| parseAuthoringConfig <| String.intercalate "\n" [
    "main_chunk_id: main",
    "module_roots: {}",
    "inputs: { root: snapshot, js_list_path: chunks.txt }",
    "unassigned_mode: {}"]
  check (emptyRoots.moduleRoots == #[("", "main")]) "empty module_roots default changed"

private def testFailures : IO Unit := do
  match Yaml.parse "value: [alpha,\n  beta\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an unterminated multiline flow collection")
  match Yaml.parse "value: [alpha,\n  , beta]\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an empty item in a multiline flow collection")
  match parseModule "source_matches:\n  - match: 'register();'\n    mystery: true\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an unsupported source_matches field")
  match parseModule "source_matches:\n  - match: 'register();'\n    bindings: [register]\n    claim_statement: true\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted a statement claim with bindings")
  match parseModule "source_matches:\n  - match: 'register();'\n    bindings: []\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an empty binding selector")
  match parseModule "source_matches:\n  - match: 'register();'\n    bindings: [register]\n    exact: true\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted exact matching without a statement claim")
  match parseModule "author_metadata: true\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an unknown module YAML field")
  match parseModule "annotations:\n  selected:\n    unknown: true\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an unknown binding annotation field")
  match parseModule "imports:\n  - module: Helpers/Invoke\n  - module: helpers/invoke\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted duplicate module imports after path canonicalization")
  match parseModule "imports:\n  - module: helpers/../invoke\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted traversal in a declared module import")
  match parseAuthoringConfig "main_chunk_id: main\nunknown_config: true\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an unknown authoring config field")
  match parseAuthoringConfig "main_chunk_id: main\nunassigned_mode: {}\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an authoring config without inputs")
  match parseAuthoringConfig "main_chunk_id: main\ninputs: {root: snapshot, js_list_path: list}\nunassigned_mode: {main: {kind: unknown}}\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an unknown unassigned_mode kind")
  match parseAuthoringConfig "main_chunk_id: main\ninputs: {root: snapshot, js_list_path: list}\nunassigned_mode: {}\nimport_order: {main: [helpers/../invoke]}\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted traversal in authored import_order")
  match Yaml.parse "value: *outside\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted an unresolved YAML alias")
  match Yaml.parse "value: 1\nvalue: 2\n" with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "accepted a duplicate YAML mapping key")

private def checkPath (kind path : String) : IO (Option String) := do
  try
    match kind with
    | "--module" => discard (readModule (System.FilePath.mk path))
    | "--config" => discard (readAuthoringConfig (System.FilePath.mk path))
    | _ => throw (IO.userError s!"expected --module or --config, got {kind}")
    pure none
  catch error => pure (some s!"{path}: {error}")

def test (args : List String) : IO Unit := do
  testModule
  testMultilineFlow
  testConfig
  testFailures
  let mut index := 0
  let mut checked := 0
  let mut failures : Array String := #[]
  while index < args.length do
    if index + 1 >= args.length then throw (IO.userError s!"missing path after {args[index]!}")
    checked := checked + 1
    if let some error ← checkPath args[index]! args[index + 1]! then
      failures := failures.push error
    index := index + 2
  if !failures.isEmpty then
    throw (IO.userError (String.intercalate "\n" failures.toList))
  if checked > 0 then IO.println s!"Parsed {checked} authored spec files."

end EsmSplit.Approaches.Operations.AuthoredSpec

def main (args : List String) : IO Unit :=
  EsmSplit.Approaches.Operations.AuthoredSpec.test args

end
