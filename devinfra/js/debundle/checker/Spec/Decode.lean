module

public import Checker.Spec.Host
public import Checker.Spec.Yaml
import Std.Data.HashMap.Basic

public section


/-! Decode Debundle authoring files into module selectors, declared imports,
chunk roots, and import order. Reject unsupported fields and retain metadata
where the authoring format permits it. -/

namespace Debundle.Checker.AuthoredSpec

open Yaml (knownKeys)

private def asciiLower (value : String) : String :=
  String.ofList (value.toList.map fun char =>
    if 'A' ≤ char && char ≤ 'Z' then Char.ofNat (char.toNat + 32) else char)

/-- Module identities are ASCII lowercase,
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
  | claimStatement (comment : Option String)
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
  annotations : Yaml := .mapping #[]
  /-- `annotations[].comment`, keyed by the annotated member's export name. -/
  bindingComments : Array (String × String) := #[]
  imports : Option (Array DeclaredImport) := none
  comment : Option String := none
  note : Option String := none
  deriving Repr, Inhabited, BEq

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
    ["match", "bindings", "claim_statement", "note", "comment"]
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
    pure { matchSource, kind := .claimStatement comment, note }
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
  knownKeys raw "module spec" ["private_helpers", "members", "source_matches", "annotations", "comment", "note", "imports"]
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
  let bindingComments ← annotationComments annotations
  let imports ← (← Yaml.find? raw "imports").mapM (parseImportList "imports")
  let comment ← optionalString raw "comment"
  let note ← optionalString raw "note"
  let privateHelpers ← optionalBool raw "private_helpers" false
  pure { members, sourceMatches, annotations, bindingComments, imports, comment, note, privateHelpers }

inductive UnassignedMode where
  | inlineInEntry
  | catchallFile (target : String)
  deriving Repr, Inhabited, BEq

@[expose] def UnassignedMode.isInline : UnassignedMode → Bool
  | .inlineInEntry => true
  | _ => false

@[expose] def UnassignedMode.catchall : UnassignedMode → Option String
  | .catchallFile owner => some owner
  | _ => none

/-- One `chunks.<id>` block. `none` is an absent key. -/
structure ChunkConfig where
  id : String
  /-- The chunk's bundle file, relative to the graph root. -/
  file : Option String := none
  moduleRoots : Array String := #[]
  unassignedMode : Option UnassignedMode := none
  importOrder : Option (Array String) := none
  imports : Option (Array DeclaredImport) := none
  deriving Repr, Inhabited, BEq

/-- A configured module tree root and the chunk that owns it. -/
structure ModuleRoot where
  rootPath : String
  chunkId : String
  deriving Repr, Inhabited, BEq

@[expose] def ChunkConfig.mode (chunk : ChunkConfig) : UnassignedMode :=
  chunk.unassignedMode.getD .inlineInEntry

structure AuthoringConfig where
  mainChunkId : String
  chunks : Array ChunkConfig
  host : Option HostSpec := none
  deriving Repr, Inhabited, BEq

/-- The block of `id`, or an empty block when the config has none. -/
@[expose] def AuthoringConfig.chunk (config : AuthoringConfig) (id : String) : ChunkConfig :=
  (config.chunks.find? (·.id == id)).getD { id }

/-- Each module root with its chunk. Without roots, the whole module tree belongs to the main chunk. -/
def AuthoringConfig.moduleRoots (config : AuthoringConfig) : Array ModuleRoot :=
  let roots := config.chunks.flatMap fun chunk => chunk.moduleRoots.map fun rootPath =>
    { rootPath, chunkId := chunk.id }
  if roots.isEmpty then #[{ rootPath := "", chunkId := config.mainChunkId }] else roots

/-- Chunks that need their source even without selectors: they list imports or move unclaimed code. -/
def AuthoringConfig.routedChunks (config : AuthoringConfig) : Array String :=
  config.chunks.filterMap fun chunk =>
    if chunk.imports.isSome || !chunk.mode.isInline then some chunk.id else none

private def parseUnassignedMode (context : String) (mode : Yaml) : Except String UnassignedMode := do
  let kind ← Yaml.getString mode "kind"
  match kind with
  | "inline_in_entry" =>
    knownKeys mode context ["kind"]
    return .inlineInEntry
  | "catchall_file" =>
    knownKeys mode context ["kind", "target"]
    let target := (← optionalString mode "target").getD "residual/unhandled"
    return .catchallFile (← (canonicalModulePath target).mapError fun why => s!"{context}: catchall_file target: {why}")
  | _ => throw s!"{context}: unsupported kind {reprStr kind}"

private def parseChunk (id : String) (block : Yaml) : Except String ChunkConfig := do
  let context := s!"chunks.{id}"
  knownKeys block context ["file", "module_roots", "unassigned_mode", "import_order", "imports"]
  let moduleRoots ← match ← Yaml.find? block "module_roots" with
    | none => pure #[]
    | some roots => Yaml.strings roots
  if moduleRoots.contains "" then throw s!"{context}.module_roots: a root must not be empty"
  return {
    id
    file := ← optionalString block "file"
    moduleRoots
    unassignedMode := ← (← Yaml.find? block "unassigned_mode").mapM (parseUnassignedMode s!"{context}.unassigned_mode")
    importOrder := ← (← Yaml.find? block "import_order").mapM fun owners => do
      (← Yaml.strings owners).mapM canonicalModulePath
    imports := ← (← Yaml.find? block "imports").mapM (parseImportList s!"{context}.imports") }

def parseAuthoringConfig (source : String) : Except String AuthoringConfig := do
  let raw ← Yaml.parse source
  -- Some specs keep names for a chunk's own bindings in `chunk_renames`. Nothing applies them.
  knownKeys raw "authoring config" ["main_chunk_id", "chunks", "inputs", "chunk_renames", "host"]
  let mainChunkId ← Yaml.getString raw "main_chunk_id"
  let chunks ← (← Yaml.entries (← Yaml.find raw "chunks")).mapM fun (id, block) => parseChunk id block
  let mut chunkOfFile : Std.HashMap String String := {}
  let mut chunkOfRoot : Std.HashMap String String := {}
  for chunk in chunks do
    if let some file := chunk.file then
      if let some other := chunkOfFile[file]? then
        throw s!"chunks.{chunk.id}.file: chunk `{other}` already names {file}"
      chunkOfFile := chunkOfFile.insert file chunk.id
    for root in chunk.moduleRoots do
      if let some other := chunkOfRoot[root]? then
        throw s!"chunks.{chunk.id}.module_roots: {root} already belongs to chunk `{other}`"
      chunkOfRoot := chunkOfRoot.insert root chunk.id
  let host ← (← Yaml.find? raw "host").mapM HostSpec.parse
  let inputs ← Yaml.find raw "inputs"
  knownKeys inputs "inputs" ["root", "js_list_path", "embedded_loaders_path"]
  let _root ← Yaml.getString inputs "root"
  let _jsListPath ← Yaml.getString inputs "js_list_path"
  let _embeddedLoadersPath ← optionalString inputs "embedded_loaders_path"
  pure { mainChunkId, chunks, host }

def readModule (path : System.FilePath) : IO Module := do
  let source ← IO.FS.readFile path
  IO.ofExcept ((parseModule source).mapError fun why => s!"{path}: {why}")

def readAuthoringConfig (path : System.FilePath) : IO AuthoringConfig := do
  let source ← IO.FS.readFile path
  IO.ofExcept ((parseAuthoringConfig source).mapError fun why => s!"{path}: {why}")

end Debundle.Checker.AuthoredSpec

end
