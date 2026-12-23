module

public import Checker.SpecYaml

public section


/-! Decode Debundle authoring files into module selectors, declared imports,
chunk roots, and import order. Reject unsupported fields and retain metadata
where the authoring format permits it. -/

namespace Debundle.Checker.AuthoredSpec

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
  /-- Look up this public name in the input chunk before resolving local pins. -/
  byExport : Bool := false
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

inductive SourceMatchKind where
  | bindings (bindings : SourceBindings)
  | claimStatement (exact : Bool) (comment : Option String)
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
  privateHelpers : Bool := false
  members : Array Member := #[]
  sourceMatches : Array SourceMatch := #[]
  /-- Structurally identify one startup statement and claim every source unit
  from the beginning of the chunk through that statement. -/
  throughMatch : Option String := none
  annotations : Yaml := .mapping #[]
  /-- `annotations[].comment`, keyed by the annotated member's export name. -/
  bindingComments : Array (String × String) := #[]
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

/-- Annotation comments, by the member export name each entry is keyed by. `note` stays in the YAML. -/
private def annotationComments (value : Yaml) : Except String (Array (String × String)) := do
  let mut comments := #[]
  for (name, annotation) in (← Yaml.entries value) do
    knownKeys annotation "annotations[]" ["comment", "note"]
    let _note ← optionalString annotation "note"
    if let some comment ← optionalString annotation "comment" then
      comments := comments.push (name, comment)
  return comments

private def parseMember (value : Yaml) : Except String Member := do
  knownKeys value "members[]" ["name", "selector"]
  let exportName ← optionalString value "name"
  let selector ← Yaml.find value "selector"
  if let some publicName ← optionalString selector "export" then
    knownKeys selector "members[].selector" ["export"]
    return { name := exportName, binding := { name := publicName, byExport := true } }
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

private def parseSourceMatch (value : Yaml) : Except String SourceMatch := do
  knownKeys value "source_matches[]"
    ["match", "bindings", "claim_statement", "exact", "note", "comment"]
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
    pure { matchSource, kind := .claimStatement exact comment, note }
  else if (← optionalBool value "exact" false) then
    throw "source_matches[].exact requires claim_statement: true"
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
  knownKeys raw "module spec" ["private_helpers", "members", "source_matches", "through_match", "annotations", "comment", "note", "imports"]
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
  let throughMatch ← optionalString raw "through_match"
  if throughMatch.any String.isEmpty then throw "through_match: expected a nonempty structural source match"
  let annotations := (← Yaml.find? raw "annotations").getD (.mapping #[])
  let annotations := if annotations == .scalar "" || annotations == .scalar "null" || annotations == .scalar "~"
    then .mapping #[] else annotations
  let bindingComments ← annotationComments annotations
  let imports ← (← Yaml.find? raw "imports").mapM (parseImportList "imports")
  let comment ← optionalString raw "comment"
  let note ← optionalString raw "note"
  let privateHelpers ← optionalBool raw "private_helpers" false
  pure { members, sourceMatches, throughMatch, annotations, bindingComments, imports, comment, note, privateHelpers }

inductive UnassignedMode where
  | inlineInEntry
  | catchallFile (target : String)
  | perAtomicGroup
  | coarseAtomicGroups (complete : Array String)
  deriving Repr, Inhabited, BEq

@[expose] def UnassignedMode.isInline : UnassignedMode → Bool
  | .inlineInEntry => true
  | _ => false

@[expose] def UnassignedMode.catchall : UnassignedMode → Option String
  | .catchallFile owner => some owner
  | _ => none

structure AuthoringConfig where
  mainChunkId : String
  moduleRoots : Array (String × String)
  importOrder : Array (String × Array String)
  chunkImports : Array (String × Array DeclaredImport) := #[]
  inputs : Yaml
  unassignedMode : Array (String × UnassignedMode)
  metadata : Array (String × Yaml) := #[]
  deriving Repr, Inhabited, BEq

/-- Non-inline policies need the source even when the chunk has no selectors. -/
def AuthoringConfig.routingChunks (config : AuthoringConfig) : Array String :=
  config.unassignedMode.filterMap fun (chunk, mode) =>
    if mode.isInline then none else some chunk

private def parseStringMap (value : Yaml) : Except String (Array (String × String)) := do
  (← Yaml.entries value).mapM fun (key, item) => return (key, ← Yaml.string item)

private def parseStringListMap (value : Yaml) : Except String (Array (String × Array String)) := do
  (← Yaml.entries value).mapM fun (key, item) => do
    let paths ← Yaml.strings item
    return (key, ← paths.mapM canonicalModulePath)

private def parseUnassignedModes (value : Yaml) : Except String (Array (String × UnassignedMode)) := do
  (← Yaml.entries value).mapM fun (chunk, mode) => do
    let kind ← Yaml.getString mode "kind"
    match kind with
    | "inline_in_entry" | "per_atomic_group" =>
      knownKeys mode "unassigned_mode[]" ["kind"]
      return (chunk, if kind == "inline_in_entry" then .inlineInEntry else .perAtomicGroup)
    | "catchall_file" =>
      knownKeys mode "unassigned_mode[]" ["kind", "target", "split_intervals"]
      let target := (← optionalString mode "target").getD "residual/unhandled"
      let owner ← (canonicalModulePath target).mapError fun why => s!"{chunk}: catchall_file target: {why}"
      let split ← optionalBool mode "split_intervals" false
      if split then throw s!"chunk {chunk}: replace split_intervals with named owners and explicit imports"
      return (chunk, .catchallFile owner)
    | "coarse_atomic_groups" =>
      knownKeys mode "unassigned_mode[]" ["kind", "complete_partial_atomic_groups_for"]
      let complete ← match ← Yaml.find? mode "complete_partial_atomic_groups_for" with
        | none => pure #[]
        | some owners => (← Yaml.valuesOrEmpty owners).mapM Yaml.string
      return (chunk, .coarseAtomicGroups (← complete.mapM canonicalModulePath))
    | _ => throw s!"unassigned_mode[]: unsupported kind {reprStr kind}"

def parseAuthoringConfig (source : String) : Except String AuthoringConfig := do
  let raw ← Yaml.parse source
  knownKeys raw "authoring config"
    ["main_chunk_id", "module_roots", "inputs", "unassigned_mode", "chunk_renames", "import_order",
      "chunk_imports"]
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
  let inputs ← Yaml.find raw "inputs"
  knownKeys inputs "inputs" ["root", "js_list_path", "embedded_loaders_path"]
  let _root ← Yaml.getString inputs "root"
  let _jsListPath ← Yaml.getString inputs "js_list_path"
  let _embeddedLoadersPath ← optionalString inputs "embedded_loaders_path"
  let unassignedMode ← parseUnassignedModes (← Yaml.find raw "unassigned_mode")
  let metadata := (← Yaml.entries raw).filter fun (key, _) =>
    !["main_chunk_id", "module_roots", "import_order", "chunk_imports", "inputs", "unassigned_mode"].contains key
  pure { mainChunkId, moduleRoots, importOrder, chunkImports, inputs, unassignedMode, metadata }

def readModule (path : System.FilePath) : IO Module := do
  let source ← IO.FS.readFile path
  IO.ofExcept ((parseModule source).mapError fun why => s!"{path}: {why}")

def readAuthoringConfig (path : System.FilePath) : IO AuthoringConfig := do
  let source ← IO.FS.readFile path
  IO.ofExcept ((parseAuthoringConfig source).mapError fun why => s!"{path}: {why}")

end Debundle.Checker.AuthoredSpec

end
