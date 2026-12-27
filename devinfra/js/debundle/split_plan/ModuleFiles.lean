module

public import ESTree.Decode
import ESTree.Map
public import ESTree.OutputCheck
public import ESTree.Print
public import ESTree.StandInSummary
public import ESTree.Units
public import SplitPlan.ModulePath
public import NativeJS.Input

public section

namespace SplitPlan.ModuleFiles

open Lean

def readJson (path : System.FilePath) : IO Json := do
  IO.ofExcept (Json.parse (← IO.FS.readFile path))

def readProgram (path : System.FilePath) : IO ESTree.Program := do
  IO.ofExcept ((ESTree.Decode.program (← readJson path)).mapError fun why => s!"{path}: {why}")

/-- A parsed module and, when available, the import writes resolved from the same source. -/
structure ParsedModule where
  program : ESTree.Program
  usedBaseUrl : Bool := false
  writtenImports : Option (List String) := none
  constructorOffsets : Option (Array Nat) := none
  /-- Native resolution with identifier spans, suitable for deriving rename edits. -/
  resolvedWithSpans : Option NativeJS.ResolvedProgram := none

/-- The graph uses the span-free identifier representation also produced by
output readback. Retain the original identifiers separately for rename edits. -/
private def withoutIdentifierSpans (program : ESTree.Program) (staticResolve : Bool) : ESTree.Program := Id.run do
  let hooks : ESTree.Map.Hooks Id := {
    identifier := fun id => if staticResolve && id.name == "url" then id else { id with span := none }
    function := pure
    taggedQuasi := pure
  }
  let body ← program.body.mapM fun top => do
    let item ← ESTree.Map.moduleItem hooks top.item
    return { top with item }
  return { program with body }

private def readNative (path : System.FilePath) (collectConstructorOffsets : Bool)
    (identifierSpans := false) : IO (NativeJS.ResolvedProgram × Option (Array Nat)) := do
  if collectConstructorOffsets then
    let parsed ← NativeJS.readModuleWithConstructorOffsets path identifierSpans
    return (parsed.resolved, some parsed.constructorOffsets)
  return (← NativeJS.readModule path identifierSpans, none)

/-- Read each static request and each literal `import()` below `baseUrl` in module `name` as the relative request for
the same file. The source text keeps its spelling, so an untouched module is still published byte for byte. -/
private def relativeRequests (baseUrl : Option String) (name : String) (program : ESTree.Program) :
    ESTree.Program × Bool :=
  let relative (source : ESTree.Literal) : StateM Bool ESTree.Literal := do
    let some target := source.string?.bind (underBaseUrl? baseUrl) | return source
    set true
    let request := relativeUrlSpecifier name target
    return { key := some (.string request), raw := some ("\"" ++ request ++ "\""), value := some (.string request),
             span := source.span }
  let dynamic : ESTree.Map.Hooks (StateM Bool) := { importSpecifier := relative, function := pure, taggedQuasi := pure }
  let rewrite (top : ESTree.TopLevel) : StateM Bool ESTree.TopLevel := do
    let item ← match top.item with
      | .import_ d => do pure (.import_ { d with source := ← relative d.source })
      | .exportNamed d@{ source := some source, .. } => do pure (.exportNamed { d with source := some (← relative source) })
      | .exportAll d => do pure (.exportAll { d with source := ← relative d.source })
      | item => ESTree.Map.moduleItem dynamic item
    return { top with item }
  let (body, usedBaseUrl) := (program.body.mapM rewrite).run false
  ({ program with body }, usedBaseUrl)

/-- Parse the file at `path`, which is module `name` of a graph served at `baseUrl` (`relativeRequests`). -/
def loadModule (path : System.FilePath) (collectConstructorOffsets := false)
    (identifierSpans := false) (staticResolve := false) (baseUrl : Option String := none)
    (name := path.fileName.getD "") : IO ParsedModule := do
  let (resolved, constructorOffsets) ← readNative path collectConstructorOffsets identifierSpans
  let (program, usedBaseUrl) := relativeRequests baseUrl name resolved.program
  let resolved := { resolved with program }
  return {
    usedBaseUrl
    program := if identifierSpans then withoutIdentifierSpans resolved.program staticResolve else resolved.program
    writtenImports := some resolved.writtenImports.toList
    constructorOffsets
    resolvedWithSpans := if identifierSpans then some resolved else none }

/-- Read the files side by side. The first failure in request order is the one reported. -/
private def readProviders (root : System.FilePath) (requests : Array String)
    (read : String → System.FilePath → IO α) : IO (Std.TreeMap String α) := do
  IO.ofExcept (SplitPlan.validateModulePaths requests.toList)
  let root ← IO.FS.realPath root
  let reading ← requests.mapM fun (name : String) => return (name, ← IO.asTask do
    let path := root / name
    unless (← IO.FS.realPath path) == path do
      throw (IO.userError s!"unsupported module alias: {name}")
    unless (← path.metadata).type == .file do
      throw (IO.userError s!"expected a regular module file: {name}")
    if ← IO.checkCanceled then throw (IO.userError "module read canceled")
    read name path)
  try
    let mut files : Std.TreeMap String α := {}
    for (name, file) in reading do
      if ← IO.checkCanceled then throw (IO.userError "module read canceled")
      files := files.insert name (← IO.ofExcept file.get)
    return files
  catch error =>
    for (_, file) in reading do IO.cancel file
    throw error

/-- The entry file of a graph: its path, its module name and the directory that module names are relative to. -/
structure EntryFile where
  path : System.FilePath
  name : String
  root : System.FilePath

/-- `root` is the entry's directory unless the caller names one above it. -/
def EntryFile.locate (path : System.FilePath) (root : Option System.FilePath) : IO EntryFile := do
  let some file := path.fileName | throw (IO.userError "expected an input filename")
  let dir := path.parent.getD "."
  let some root := root | return { path, name := file, root := dir }
  -- Real directories, as for dependencies (`readProviders`), so that `name` has no `..` or link.
  let above := (← IO.FS.realPath root).components
  let within := (← IO.FS.realPath dir).components
  unless above.isPrefixOf within do
    throw (IO.userError s!"the graph root {root} does not contain the entry {path}")
  return { path, name := "/".intercalate (within.drop above.length ++ [file]), root }

/-- The entry at `path` whose module is called `name`, so that the root follows. If `path` does not end with `name`,
the entry gets its default name, and the caller's comparison with `name` fails. -/
def EntryFile.named (path : System.FilePath) (name : String) : IO EntryFile := do
  let within := name.splitOn "/"
  let whole := path.components
  let above := whole.take (whole.length - within.length)
  if above ++ within != whole then return ← locate path none
  let root := "/".intercalate above
  locate path (some (if above.isEmpty then "." else if root.isEmpty then "/" else root))

/-- Parse a dependency layer while the caller checks the preceding one. -/
def startReadModules (root : System.FilePath) (requests : Array String)
    (collectConstructorOffsets := false) (identifierSpans := false) (baseUrl : Option String := none) :
    IO (Task (Except IO.Error (Std.TreeMap String ParsedModule))) :=
  let read name path := loadModule path collectConstructorOffsets (identifierSpans := identifierSpans)
    (staticResolve := identifierSpans) (baseUrl := baseUrl) (name := name)
  IO.asTask (readProviders root requests read) Task.Priority.dedicated

/-- Summarize requests for opaque stand-ins alongside any full module reads. -/
def startSummarizeModules (root : System.FilePath) (requests : Array String) (baseUrl : Option String := none) :
    IO (Task (Except IO.Error (Std.TreeMap String (ESTree.StandInSummary.Summary × Bool)))) := do
  let read name path := do
    let parsed ← NativeJS.readModule path
    let (program, usedBaseUrl) := relativeRequests baseUrl name parsed.program
    let summary ← IO.ofExcept ((ESTree.StandInSummary.summarize program parsed.writtenImports.toList).mapError
      fun why => s!"{path}: {why}")
    return (summary, usedBaseUrl)
  let summarize := do
    try
      readProviders root requests read
    catch
      | .noFileOrDirectory path _ _ =>
        throw (IO.userError s!"JavaScript frontend failed: ENOENT: no such file or directory, lstat '{path}'")
      | error => throw (IO.userError s!"JavaScript frontend failed: {error}")
  IO.asTask summarize Task.Priority.dedicated

/-- Preserve module headers and use the same ordered declaration units as the linker. -/
private def unitProgram (program : ESTree.Program) : Except String ESTree.Program := do
  return { program with body := ← ESTree.Units.nodes program }

/-- Publication renames a sibling staging directory onto this path. Trailing separators and `.`
segments name the same directory. A path without a final directory name has no parent to stage in. -/
def outputDirectory (out : System.FilePath) : Except String System.FilePath := do
  let parts := ((out.toString.splitOn "/").reverse.dropWhile fun p => p.isEmpty || p == ".").reverse
  let dir : System.FilePath := ⟨"/".intercalate parts⟩
  unless dir.fileName.isSome do
    throw s!"output path {out} must end in a directory name"
  return dir

structure OutputPart where
  programs : ESTree.Files
  source : String
  sourceNodes : Array ESTree.TopLevel := #[]
  constructorOffsets : Option (Array Nat) := none
  /-- An unchanged input module is staged and compared byte for byte. Its
`programs` entry is the annotated ESTree parsed from `source`, which stands for
the reread file: the frontend parses equal bytes to equal trees. -/
  verbatim : Bool := false
  /-- `source` stands for a module the host supplies: it is reread like a verbatim module, but no file is written. -/
  host : Bool := false
  /-- Import writes from native resolution, reusable after verifying the verbatim bytes. -/
  writtenImports : Option (List String) := none
  /-- A verbatim module the checker modeled as an opaque stand-in from a
  summary of the same bytes; the frontend only compares its bytes. -/
  standIn : Bool := false
  /-- Printed names of renamed module-scope bindings, `(identity, display)`.
  `programs` already spells them; the printer also rewrites them in the
  source text it copies for callables. -/
  renames : List (String × String) := []
  /-- Native resolution with identifier spans, used for rename checking when its text
  matches this part's source. -/
  parsed : Option (Task (Except String NativeJS.ResolvedProgram)) := none
  /-- Text printed before body items, by module and item index: the authored spec
  comments. Rereading checks each gap holds exactly this text. -/
  leading : Std.TreeMap String (Array (Nat × String)) := {}

/-- The reread output modules, by path, with their declaration units as the body. -/
structure Readback where
  directory : System.FilePath
  files : ESTree.Files
  /-- Imported bindings each module assigns, from the same parse as its ESTree. -/
  writtenImports : Std.TreeMap String (List String)
  constructorOffsets : Std.TreeMap String (Array Nat) := {}

private partial def modulePaths (dir : System.FilePath) (parentPath : String) : IO (List String) := do
  let mut names := []
  for entry in ← dir.readDir do
    let name := parentPath ++ entry.fileName
    match (← entry.path.symlinkMetadata).type with
    | .dir => names := (← modulePaths entry.path (name ++ "/")) ++ names
    | .file => names := name :: names
    | _ => throw (IO.userError s!"expected a regular module file at {entry.path}")
  return names

def compareDirectory
    (parts : List (OutputPart × Thunk (Except String ESTree.OutputCheck.Original)))
    (dir : System.FilePath) (collectConstructorOffsets : Bool := false) : IO Readback := do
  unless (← dir.symlinkMetadata).type == .dir do
    throw (IO.userError s!"expected a module directory at {dir}")
  let wanted := ((parts.filter (!·.1.host)).flatMap (·.1.programs.keys)).mergeSort (· ≤ ·)
  let actual := (← modulePaths dir "").mergeSort (· ≤ ·)
  unless wanted == actual do
    let missing := wanted.filter fun name => !actual.contains name
    let unexpected := actual.filter fun name => !wanted.contains name
    let details := (if missing.isEmpty then [] else ["missing: " ++ ", ".intercalate missing]) ++
      (if unexpected.isEmpty then [] else ["unexpected: " ++ ", ".intercalate unexpected])
    throw (IO.userError ("output module set differs; " ++ "; ".intercalate details))
  -- Every file is read and compared by itself. The first failure in module order is the one reported.
  let reading ← parts.flatMapM fun (part, original) => part.programs.toList.mapM fun (name, planned) =>
    return (name, ← IO.asTask do
      let original ← if part.verbatim then pure none else some <$> IO.ofExcept original.get
      let path := dir / name
      if part.verbatim && !part.host then
        unless (← IO.FS.readBinFile path) == part.source.toUTF8 do
          throw (IO.userError s!"unchanged module {name} differs from its input")
      let (parsed, siteOffsets) : NativeJS.ResolvedProgram × Option (Array Nat) ←
        match part.verbatim, part.standIn, part.writtenImports with
        | true, true, _ => pure ({ program := planned, writtenImports := #[] }, none)
        | true, false, some written => pure ({ program := planned, writtenImports := written.toArray }, none)
        | true, false, none => pure (← IO.ofExcept (NativeJS.resolveSource part.source), none)
        | false, _, _ => readNative path collectConstructorOffsets
      let program ← match original with
        | some original =>
          IO.ofExcept <| (ESTree.OutputCheck.checkLeading planned parsed.program (part.leading.getD name #[])).mapError
            fun why => s!"output module {name}: {why}"
          IO.ofExcept <| (ESTree.OutputCheck.compare original planned parsed.program).mapError fun why =>
            s!"output module {name} differs from its generated ESTree: {why}"
        | none => IO.ofExcept (unitProgram parsed.program)
      return (program, siteOffsets, parsed.writtenImports.toList))
  let mut readback : Readback := { directory := dir, files := {}, writtenImports := {} }
  for (name, file) in reading do
    let (program, siteOffsets, writtenImports) ← IO.ofExcept file.get
    let constructorOffsets := match siteOffsets with
      | some offsets => readback.constructorOffsets.insert name offsets
      | none => readback.constructorOffsets
    readback := { readback with
                  files := readback.files.insert name program
                  constructorOffsets
                  writtenImports := readback.writtenImports.insert name writtenImports }
  return readback

private def stageModule (stage : System.FilePath) (name text : String) : IO Unit := do
  let file := stage / name
  IO.FS.createDirAll (file.parent.getD stage)
  IO.FS.writeFile file text

/-- Emit opt-in publication substage timings on stderr without changing the
normal CLI output. The caller's total `publish` timer remains the envelope. -/
private def profilePublicationStage {α : Type} (name : String) (action : IO α) : IO α := do
  unless (← IO.getEnv "DEBUNDLE_PROFILE") == some "1" do return ← action
  let start ← IO.monoNanosNow
  try
    action
  finally
    let elapsed := (← IO.monoNanosNow) - start
    IO.eprintln s!"debundle-profile publish-{name} {elapsed} ns"

/-- Return zero on success or the platform error code. A destination created
during verification must survive even when it is an empty directory. -/
@[extern "debundle_promote_exclusive"]
private opaque promoteExclusive (stage out : @& String) : IO UInt32

/-- Verify every staged module before publishing the directory by exclusive rename. -/
def certifyOutput {α : Type} (parts : List OutputPart) (out work : System.FilePath)
    (check : Readback → IO (Except String α))
    (collectConstructorOffsets := false) :
    IO (Except String α) := do
  let names := (parts.filter (!·.host)).flatMap (·.programs.keys)
  IO.ofExcept (SplitPlan.validateModulePaths names)
  unless names.Nodup do
    throw (IO.userError "output module path collision")
  -- The printer and the output comparison share each part's parsed source.
  let originals := parts.map fun part => (part, Thunk.mk fun _ =>
    ESTree.OutputCheck.originalOf part.source part.renames fun _ =>
      match part.parsed.map Task.get with
      | some (.ok resolved) =>
        if resolved.program.sourceText == some part.source then .ok resolved
        else ESTree.OutputCheck.parseOriginal part.source
      | _ => ESTree.OutputCheck.parseOriginal part.source)
  let routes := Std.HashSet.ofList names
  for name in names do
    let mut ancestor := ""
    for segment in (name.splitOn "/").dropLast do
      ancestor := if ancestor.isEmpty then segment else ancestor ++ "/" ++ segment
      if routes.contains ancestor then
        throw (IO.userError s!"output module {name} crosses output file {ancestor}")
  let some outputName := out.fileName | throw (IO.userError "expected an output directory name")
  let parent := out.parent.getD "."
  IO.FS.createDirAll parent
  let parent ← IO.FS.realPath parent
  let out := parent / outputName
  let stage := parent / (".split-proof-" ++ work.fileName.get!)
  IO.FS.createDir stage
  let promoted ← IO.mkRef false
  try
    profilePublicationStage "write" do
      let writing ← originals.mapM fun (part, original) => IO.asTask do
        if part.host then return
        if part.verbatim then
          let [name] := part.programs.keys |
            throw (IO.userError "expected one module for a verbatim source")
          stageModule stage name part.source
        else
          let original ← IO.ofExcept original.get
          for (name, program) in part.programs.toList do
            let text ← IO.ofExcept ((ESTree.Print.program original program (part.leading.getD name #[])).mapError fun why =>
              s!"printing {name}: {why}")
            stageModule stage name text
      -- Wait for all of them, so that none writes to a stage that a failure removed.
      let written := writing.map Task.get
      for done in written do IO.ofExcept done
    let readback ← profilePublicationStage "readback" <| compareDirectory originals stage collectConstructorOffsets
    let result ← profilePublicationStage "verify" <| check readback
    if result.isOk then
      let error ← promoteExclusive stage.toString out.toString
      unless error == 0 do
        throw (IO.userError s!"cannot publish to {out} without replacing an existing path (OS error {error})")
      promoted.set true
    return result
  finally
    unless ← promoted.get do
      match ← stage.symlinkMetadata.toBaseIO with
      | .ok metadata =>
        if metadata.type == .dir then IO.FS.removeDirAll stage
      | .error (.noFileOrDirectory ..) => pure ()
      | .error error => throw error

end SplitPlan.ModuleFiles

end
