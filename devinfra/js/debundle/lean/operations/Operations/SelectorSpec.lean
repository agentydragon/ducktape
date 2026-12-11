module

public import Operations.SpecYaml

public section

/-! Decode Debundle authoring files into module selectors, declared imports,
chunk roots, and import order. Reject unsupported fields and retain metadata
where the authoring format permits it. -/

namespace EsmSplit.Approaches.Operations.AuthoredSpec

private def asciiLower (value : String) : String :=
  String.ofList (value.toList.map fun char =>
    if 'A' ≤ char && char ≤ 'Z' then Char.ofNat (char.toNat + 32) else char)

/-- Match Rust's `ModulePath::parse`: module identities are ASCII lowercase,
relative slash-separated paths, with surrounding slashes trimmed. -/
def canonicalModulePath (raw : String) : Except String String := do
  if raw.toList.contains '\\' then
    throw s!"not a valid relative module path: {repr raw}"
  let trimmed := raw.toList.dropWhile (· == '/') |>.reverse.dropWhile (· == '/') |>.reverse
  let normalized := asciiLower (String.ofList trimmed)
  if normalized.isEmpty || (normalized.splitOn "/").any fun part =>
      part.isEmpty || part == "." || part == ".." then
    throw s!"not a valid relative module path: {repr raw}"
  pure normalized

inductive BindingKind where
  | variable_declarator
  | function_declaration
  | class_declaration
  | import_specifier
  deriving Repr, Inhabited, BEq

namespace BindingKind

def parse (raw : String) : Except String BindingKind :=
  match raw with
  | "variable_declarator" => .ok .variable_declarator
  | "function_declaration" => .ok .function_declaration
  | "class_declaration" => .ok .class_declaration
  | "import_specifier" => .ok .import_specifier
  | _ => .error s!"unsupported binding kind {reprStr raw}"

end BindingKind

structure BindingSelector where
  name : String
  kind : Option BindingKind := none
  deriving Repr, Inhabited, BEq

structure Member where
  name : Option String
  binding : BindingSelector
  deriving Repr, Inhabited, BEq

inductive SourceBinding where
  | local (name : String)
  | detailed (localName : String) (name : Option String)
  deriving Repr, Inhabited, BEq

structure SourceBindings where
  first : SourceBinding
  rest : Array SourceBinding
  deriving Repr, Inhabited, BEq

def SourceBindings.toArray (bindings : SourceBindings) : Array SourceBinding :=
  #[bindings.first] ++ bindings.rest

structure NoReentryCall where
  callbackArguments : Array Nat
  deriving Repr, Inhabited, BEq

inductive SourceMatchKind where
  | bindings (bindings : SourceBindings)
  | claimStatement (exact : Bool) (noReentryCall : Option NoReentryCall) (comment : Option String)
  deriving Repr, Inhabited, BEq

structure SourceMatch where
  matchSource : String
  kind : SourceMatchKind
  note : Option String := none
  deriving Repr, Inhabited, BEq

inductive DeclaredImport where
  | module (path : String)
  | chunk (id : String)
  | qualified (id path : String)
  deriving Repr, Inhabited, BEq

structure Module where
  members : Array Member := #[]
  sourceMatches : Array SourceMatch := #[]
  annotations : Yaml := .mapping #[]
  imports : Option (Array DeclaredImport) := none
  comment : Option String := none
  note : Option String := none
  deriving Repr, Inhabited, BEq

private def knownKeys (value : Yaml) (context : String) (allowed : List String) : Except String Unit := do
  for (key, _) in (← Yaml.entries value) do
    unless allowed.contains key do throw (s!"{context}: unsupported field " ++ reprStr key)

private def optionalString (value : Yaml) (key : String) : Except String (Option String) := do
  match ← Yaml.find? value key with
  | none => pure none
  | some field => some <$> Yaml.string field

private def optionalBool (value : Yaml) (key : String) (default : Bool) : Except String Bool := do
  match ← Yaml.find? value key with
  | none => pure default
  | some (.scalar "true") => pure true
  | some (.scalar "false") => pure false
  | some _ => throw s!"{key}: expected `true` or `false`"

private def validateOptionalEnum (value : Yaml) (key : String) (allowed : List String) : Except String Unit := do
  match ← Yaml.find? value key with
  | none => pure ()
  | some raw =>
    let spelling ← Yaml.string raw
    unless allowed.contains spelling do
      throw s!"{key}: unsupported value {reprStr spelling}"

private def validateAnnotations (value : Yaml) : Except String Unit := do
  for (_, annotation) in (← Yaml.entries value) do
    knownKeys annotation "annotations[]"
      ["retained_record_factory", "purity", "initializer_purity", "initializer_binding_effects",
        "initializer_external_effects", "effect", "pure_members", "no_sync_callback_members",
        "comment", "note"]
    let _retainedRecordFactory ← optionalBool annotation "retained_record_factory" false
    validateOptionalEnum annotation "purity" ["default", "pure", "pure_new"]
    validateOptionalEnum annotation "initializer_purity" ["default", "pure"]
    validateOptionalEnum annotation "initializer_binding_effects" ["source_only"]
    validateOptionalEnum annotation "initializer_external_effects" ["isolated", "private_metadata"]
    validateOptionalEnum annotation "effect"
      ["default", "typescript_decorate_helper", "typescript_metadata_decorate_helper",
        "typescript_metadata_decorate_helper_with_member_decorators",
        "typescript_metadata_decorate_helper_three_args"]
    for key in ["pure_members", "no_sync_callback_members"] do
      match ← Yaml.find? annotation key with
      | none => pure ()
      | some names =>
        let _members ← (← Yaml.valuesOrEmpty names).mapM Yaml.string
    let _comment ← optionalString annotation "comment"
    let _note ← optionalString annotation "note"

private def parseMember (value : Yaml) : Except String Member := do
  knownKeys value "members[]" ["name", "selector"]
  let exportName ← optionalString value "name"
  let selector ← Yaml.find value "selector"
  knownKeys selector "members[].selector" ["binding"]
  let binding ← Yaml.find selector "binding"
  knownKeys binding "members[].selector.binding" ["name", "kind"]
  let bindingName ← Yaml.getString binding "name"
  let kind ← match ← optionalString binding "kind" with
    | none => pure none
    | some raw =>
      some <$> (BindingKind.parse raw).mapError fun error =>
        s!"members[].selector.binding.kind: {error}"
  let selector : BindingSelector := { name := bindingName, kind := kind }
  pure { name := exportName, binding := selector }

private def parseSourceBinding (value : Yaml) : Except String SourceBinding := do
  match value with
  | .scalar name => pure (.local name)
  | .mapping _ =>
    knownKeys value "source_matches[].bindings[]" ["local", "name"]
    let localName ← Yaml.getString value "local"
    let name ← optionalString value "name"
    pure (.detailed localName name)
  | _ => throw "source_matches[].bindings[]: expected a string or mapping"

private def parseNoReentry (value : Yaml) : Except String NoReentryCall := do
  knownKeys value "no_reentry_call" ["callback_arguments"]
  let raw ← Yaml.find value "callback_arguments"
  let args ← Yaml.values raw
  if args.isEmpty then throw "no_reentry_call.callback_arguments must be nonempty"
  let args ← args.mapM fun arg => do
    let .scalar text := arg | throw "no_reentry_call.callback_arguments must contain integers"
    let some position := text.toNat? | throw "no_reentry_call.callback_arguments must contain natural numbers"
    pure position
  for arg in args do
    if (args.toList.filter (· == arg)).length > 1 then
      throw s!"no_reentry_call.callback_arguments contains duplicate position {arg}"
  pure { callbackArguments := args }

private def parseSourceMatch (value : Yaml) : Except String SourceMatch := do
  knownKeys value "source_matches[]"
    ["match", "bindings", "claim_statement", "exact", "no_reentry_call", "note", "comment"]
  let matchSource ← Yaml.getString value "match"
  let bindings ← match ← Yaml.find? value "bindings" with
    | none => pure #[]
    | some raw => do
      let rows ← Yaml.values raw
      rows.mapM parseSourceBinding
  let claimStatement ← optionalBool value "claim_statement" false
  let note ← optionalString value "note"
  let comment ← optionalString value "comment"
  if claimStatement && !bindings.isEmpty then
    throw "source_matches[]: claim_statement cannot be combined with bindings"
  if claimStatement then
    let exact ← optionalBool value "exact" false
    let noReentryCall ← match ← Yaml.find? value "no_reentry_call" with
      | none => pure none
      | some raw => some <$> parseNoReentry raw
    pure { matchSource, kind := .claimStatement exact noReentryCall comment, note }
  else if (← optionalBool value "exact" false) then
    throw "source_matches[].exact requires claim_statement: true"
  else if (← Yaml.find? value "no_reentry_call").isSome then
    throw "source_matches[].no_reentry_call requires claim_statement: true"
  else if comment.isSome then
    throw "source_matches[].comment requires claim_statement: true"
  else if let some first := bindings[0]? then
    pure { matchSource, kind := .bindings { first, rest := bindings.extract 1 bindings.size }, note }
  else
    throw "source_matches[] has no bindings or claim_statement"

private def parseImport (context : String) (value : Yaml) : Except String DeclaredImport := do
  knownKeys value context ["module", "chunk"]
  match (← Yaml.find? value "module"), (← Yaml.find? value "chunk") with
  | some module, none => do
    let path ← Yaml.string module
    .module <$> canonicalModulePath path
  | none, some chunk => .chunk <$> Yaml.string chunk
  | some module, some chunk => do
    return .qualified (← Yaml.string chunk) (← canonicalModulePath (← Yaml.string module))
  | none, none => throw s!"{context}: expected `module`, `chunk`, or both"

private def parseImportList (context : String) (value : Yaml) : Except String (Array DeclaredImport) := do
  let rows ← Yaml.values value
  let imports ← rows.mapM (parseImport (context ++ "[]"))
  for entry in imports do
    if (imports.toList.filter (· == entry)).length > 1 then
      throw s!"{context}: duplicate entry {repr entry}"
  return imports

def parseModule (source : String) : Except String Module := do
  let raw ← Yaml.parse source
  knownKeys raw "module spec" ["members", "source_matches", "annotations", "comment", "note", "imports"]
  let members ← match ← Yaml.find? raw "members" with
    | none => pure #[]
    | some rows => do
      let rows ← Yaml.valuesOrEmpty rows
      rows.mapM parseMember
  let sourceMatches ← match ← Yaml.find? raw "source_matches" with
    | none => pure #[]
    | some rows => do
      let rows ← Yaml.valuesOrEmpty rows
      rows.mapM parseSourceMatch
  let annotations := (← Yaml.find? raw "annotations").getD (.mapping #[])
  let annotations := if annotations == .scalar "" || annotations == .scalar "null" || annotations == .scalar "~"
    then .mapping #[] else annotations
  let _annotationEntries ← Yaml.entries annotations
  validateAnnotations annotations
  let imports ← match ← Yaml.find? raw "imports" with
    | none => pure none
    | some rows =>
      let imports ← parseImportList "imports" rows
      if imports.isEmpty then throw "imports: an empty list; omit `imports` to derive module imports"
      pure (some imports)
  let comment ← optionalString raw "comment"
  let note ← optionalString raw "note"
  pure { members, sourceMatches, annotations, imports, comment, note }

structure StartupPhases where
  /-- Inclusive executable-ordinal ranges to keep in one phase. -/
  colocate : Array (Nat × Nat) := #[]
  retained : Option (Nat × Nat) := none
  deriving Repr, Inhabited, BEq

structure AuthoringConfig where
  mainChunkId : String
  moduleRoots : Array (String × String)
  importOrder : Array (String × Array String)
  chunkImports : Array (String × Array DeclaredImport) := #[]
  startupPhases : Array (String × StartupPhases) := #[]
  inputs : Yaml
  unassignedMode : Yaml
  metadata : Array (String × Yaml) := #[]
  deriving Repr, Inhabited, BEq

private def parseStringMap (value : Yaml) : Except String (Array (String × String)) := do
  (← Yaml.entries value).mapM fun (key, item) => return (key, ← Yaml.string item)

private def parseStringListMap (value : Yaml) : Except String (Array (String × Array String)) := do
  (← Yaml.entries value).mapM fun (key, item) => do
    let paths ← Yaml.strings item
    return (key, ← paths.mapM canonicalModulePath)

private def validateUnassignedModes (value : Yaml) : Except String Unit := do
  for (_, mode) in (← Yaml.entries value) do
    let kind ← Yaml.getString mode "kind"
    match kind with
    | "inline_in_entry" | "per_atomic_group" =>
      knownKeys mode "unassigned_mode[]" ["kind"]
    | "catchall_file" =>
      knownKeys mode "unassigned_mode[]" ["kind", "target"]
      let _target ← optionalString mode "target"
    | "coarse_atomic_groups" =>
      knownKeys mode "unassigned_mode[]" ["kind", "complete_partial_atomic_groups_for"]
      match ← Yaml.find? mode "complete_partial_atomic_groups_for" with
      | none => pure ()
      | some owners =>
        let _owners ← (← Yaml.valuesOrEmpty owners).mapM Yaml.string
    | _ => throw s!"unassigned_mode[]: unsupported kind {reprStr kind}"

private def parseOrdinalRange (context : String) (row : Yaml) : Except String (Nat × Nat) := do
  knownKeys row context ["first", "last"]
  let ordinal (key : String) := do
    let text ← Yaml.getString row key
    let some n := text.toNat? | throw s!"{context}.{key}: expected a nonnegative ordinal"
    pure n
  let first ← ordinal "first"
  let last ← ordinal "last"
  unless first ≤ last do throw s!"{context}: reversed range {first}–{last}"
  return (first, last)

private def parseStartupPhases (value : Yaml) : Except String (Array (String × StartupPhases)) := do
  (← Yaml.entries value).mapM fun (chunk, options) => do
    let context := s!"startup_phases.{chunk}"
    knownKeys options context ["colocate", "retained"]
    let colocate ← match ← Yaml.find? options "colocate" with
      | none => pure #[]
      | some value => (← Yaml.valuesOrEmpty value).mapM (parseOrdinalRange s!"{context}.colocate[]")
    let retained ← (← Yaml.find? options "retained").mapM (parseOrdinalRange s!"{context}.retained")
    return (chunk, { colocate, retained })

def parseAuthoringConfig (source : String) : Except String AuthoringConfig := do
  let raw ← Yaml.parse source
  knownKeys raw "authoring config"
    ["main_chunk_id", "module_roots", "inputs", "host_behavior", "program_premises",
      "browser_harness", "write_js_tree", "unassigned_mode", "chunk_analysis_options",
      "chunk_export_purity", "chunk_renames", "import_order", "chunk_imports", "startup_phases"]
  let mainChunkId ← Yaml.getString raw "main_chunk_id"
  let moduleRoots ← match ← Yaml.find? raw "module_roots" with
    | none => pure #[("", mainChunkId)]
    | some (.mapping #[]) | some (.scalar "") | some (.scalar "null") | some (.scalar "~") =>
      pure #[("", mainChunkId)]
    | some value => do
      let roots ← parseStringMap value
      if roots.any (fun (root, _) => root.isEmpty) then
        throw "module_roots: explicit root must not be empty"
      pure roots
  let importOrder ← match ← Yaml.find? raw "import_order" with
    | none => pure #[]
    | some value => parseStringListMap value
  let chunkImports ← match ← Yaml.find? raw "chunk_imports" with
    | none => pure #[]
    | some value => (← Yaml.entries value).mapM fun (chunk, rows) => do
      return (chunk, ← parseImportList s!"chunk_imports.{chunk}" rows)
  let startupPhases ← match ← Yaml.find? raw "startup_phases" with
    | none => pure #[]
    | some value => parseStartupPhases value
  let inputs ← Yaml.find raw "inputs"
  knownKeys inputs "inputs" ["root", "js_list_path", "embedded_loaders_path"]
  let _root ← Yaml.getString inputs "root"
  let _jsListPath ← Yaml.getString inputs "js_list_path"
  let _embeddedLoadersPath ← optionalString inputs "embedded_loaders_path"
  let unassignedMode ← Yaml.find raw "unassigned_mode"
  let _unassignedModeEntries ← Yaml.entries unassignedMode
  validateUnassignedModes unassignedMode
  let metadata := (← Yaml.entries raw).filter fun (key, _) =>
    !["main_chunk_id", "module_roots", "import_order", "chunk_imports", "startup_phases", "inputs", "unassigned_mode"].contains key
  pure { mainChunkId, moduleRoots, importOrder, chunkImports, startupPhases, inputs, unassignedMode, metadata }

def readModule (path : System.FilePath) : IO Module := do
  let source ← IO.FS.readFile path
  IO.ofExcept ((parseModule source).mapError fun why => s!"{path}: {why}")

def readAuthoringConfig (path : System.FilePath) : IO AuthoringConfig := do
  let source ← IO.FS.readFile path
  IO.ofExcept ((parseAuthoringConfig source).mapError fun why => s!"{path}: {why}")

end EsmSplit.Approaches.Operations.AuthoredSpec

end
