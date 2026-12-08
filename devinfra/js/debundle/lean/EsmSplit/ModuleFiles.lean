import EsmSplit.ESTree.Decode
import EsmSplit.ESTree.Encode
import EsmSplit.ESTree.OutputCheck
import EsmSplit.ESTree.Print
import EsmSplit.ESTree.StandInSummary
import EsmSplit.ESTreeUnits
import EsmSplit.ModulePath
import NativeJs.Input

namespace EsmSplit.ModuleFiles

open Lean

/-- A certification refusal keeps user-facing diagnostics and structured probe details together
until the CLI emits its verdict. -/
structure CertificationRefusal where
  reason : String
  reasonCode : Option String := none
  observation : Option Json := none

/-- Optional stderr timing keeps stdout available for the certification verdict. -/
def timePhase (enabled : Bool) (phase : String) (action : Unit → IO α) : IO α := do
  unless enabled do
    return ← action ()
  let start ← IO.monoMsNow
  try
    action ()
  finally
    let elapsed := (← IO.monoMsNow) - start
    IO.eprintln (Json.mkObj [("phase", toJson phase), ("elapsed_ms", toJson elapsed)]).compress

/-- A frontend process in flight. Its stderr is drained concurrently. -/
structure FrontendRun where
  child : IO.Process.Child ⟨.null, .null, .piped⟩
  stderr : Task (Except IO.Error String)

/-- Start the shared Acorn frontend and ESTree printer. Bazel supplies the runfile and
the native Lake binary locates the same entry point beside the project. -/
def startJavascript (flags : Array String) (paths : Array System.FilePath) : IO FrontendRun := do
  let cwd ← IO.currentDir
  let args := flags ++ paths.map fun p => (if p.isAbsolute then p else cwd / p).toString
  let (cmd, args) ←
    match ← IO.getEnv "DEBUNDLE_LEAN_MODULE_IO" with
    | some "" => throw (IO.userError
        "Node helper unavailable. Use //devinfra/js/debundle/lean:operations_with_node for Acorn or Node modes.")
    | some exe => pure (exe, args)
    | none =>
      do
        -- Lake builds the executable at <project>/.lake/build/bin/<name>.
        let mut root ← IO.appPath
        for _ in [:4] do
          root := root.parent.getD "."
        pure ("node", #[toString (root / "translation" / "module_io.mjs")] ++ args)
  let child ← IO.Process.spawn { cmd, args, stdin := .null, stdout := .null, stderr := .piped }
  let stderr ← IO.asTask child.stderr.readToEnd Task.Priority.dedicated
  return { child, stderr }

def FrontendRun.finish (run : FrontendRun) : IO Unit := do
  let exitCode ← run.child.wait
  let stderr ← IO.ofExcept run.stderr.get
  unless exitCode == 0 do
    throw (IO.userError s!"JavaScript frontend failed: {stderr.trimAscii}")

/-- Stop a run whose result is no longer needed. -/
def FrontendRun.cancel (run : FrontendRun) : IO Unit := do
  run.child.kill
  let _ ← run.child.wait

def javascript (flags : Array String) (paths : Array System.FilePath) : IO Unit := do
  (← startJavascript flags paths).finish

def readJson (path : System.FilePath) : IO Json := do
  IO.ofExcept (Json.parse (← IO.FS.readFile path))

def readProgram (path : System.FilePath) : IO ESTree.Program := do
  IO.ofExcept ((ESTree.Decode.program (← readJson path)).mapError fun why => s!"{path}: {why}")

/-- Whether the selected frontend parses raw JavaScript in Lean. -/
def useNativeFrontend : IO Bool := do
  match ← IO.getEnv "DEBUNDLE_LEAN_JS_FRONTEND" with
  | none | some "native" => return true
  | some "acorn" => return false
  | some value => throw (IO.userError s!"unknown DEBUNDLE_LEAN_JS_FRONTEND '{value}' (expected acorn or native)")

/-- A parsed module and, when available, the import writes resolved from the same source. -/
structure ParsedModule where
  program : ESTree.Program
  writtenImports : Option (List String) := none
  constructorOffsets : Option (Array Nat) := none

private def readNativeModule (path : System.FilePath) (sourceHash : Option String)
    (collectConstructorOffsets : Bool) : IO ParsedModule := do
  if collectConstructorOffsets then
    let parsed ← NativeJs.readModuleWithConstructorOffsets path sourceHash
    return { program := parsed.resolved.program
             writtenImports := some parsed.resolved.writtenImports.toList
             constructorOffsets := some parsed.constructorOffsets }
  let resolved ← NativeJs.readModule path sourceHash
  return { program := resolved.program, writtenImports := some resolved.writtenImports.toList }

def loadModule (path work : System.FilePath) (validateSnapshot : Bool)
    (sourceHash : Option String := none) (collectConstructorOffsets := false) : IO ParsedModule := do
  if path.extension == some "js" || path.extension == some "mjs" then
    if ← useNativeFrontend then
      return ← readNativeModule path sourceHash collectConstructorOffsets
    let parsed := work / "source.json"
    let flags := sourceHash.elim #["--parse"] fun digest => #["--parse-sha256", digest]
    javascript flags #[path, parsed]
    return { program := ← readProgram parsed }
  if sourceHash.isSome then
    throw (IO.userError "resolved placements require JavaScript source bytes")
  if validateSnapshot then
    let parsed := work / "source.json"
    javascript #["--load-input"] #[path, parsed]
    return { program := ← readProgram parsed }
  let program ← readProgram path
  match program.annotationVersion with
  | some 2 => return { program }
  | some v => throw (IO.userError s!"unsupported annotationVersion: {v}")
  | none =>
    let upgraded := work / "upgraded.json"
    javascript #["--load-input"] #[path, upgraded]
    return { program := ← readProgram upgraded }

def loadProgram (path work : System.FilePath) (validateSnapshot : Bool)
    (sourceHash : Option String := none) : IO ESTree.Program := do
  return (← loadModule path work validateSnapshot sourceHash).program

def writeProgramManifest (programs : ESTree.Files) (work : System.FilePath) : IO System.FilePath := do
  let manifest := work / "output-programs.json"
  IO.FS.writeFile manifest (ESTree.Encode.files programs).compress
  return manifest

/-- A Node frontend request that produces a JSON file. -/
structure FrontendRead where
  run : FrontendRun
  output : System.FilePath

/-- Parsing of requested modules, in flight. -/
inductive ModuleRead where
  | acorn (read : FrontendRead)
  | native (task : Task (Except IO.Error (Std.TreeMap String ParsedModule)))

def ModuleRead.finish : ModuleRead → IO (Std.TreeMap String ParsedModule)
  | .acorn read => do
    read.run.finish
    let files ← IO.ofExcept (ESTree.Decode.files (← readJson read.output))
    return files.map fun _ program => { program }
  | .native task => IO.ofExcept task.get

def ModuleRead.cancel : ModuleRead → IO Unit
  | .acorn read => read.run.cancel
  | .native task => IO.cancel task

private def readNativeProviders (root : System.FilePath) (requests : Array String)
    (read : String → System.FilePath → IO α) : IO (Std.TreeMap String α) := do
  IO.ofExcept (EsmSplit.validateModulePaths requests.toList)
  let root ← IO.FS.realPath root
  let mut files : Std.TreeMap String α := {}
  for name in requests do
    if ← IO.checkCanceled then throw (IO.userError "module read canceled")
    let path := root / name
    unless (← IO.FS.realPath path) == path do
      throw (IO.userError s!"unsupported module alias: {name}")
    unless (← path.metadata).type == .file do
      throw (IO.userError s!"expected a regular module file: {name}")
    files := files.insert name (← read name path)
  return files

/-- Start parsing requests. Check any supplied digest against the bytes being parsed. -/
def startReadModules (root work : System.FilePath) (requests : Array String)
    (digests : List (String × String)) (collectConstructorOffsets := false) : IO ModuleRead := do
  if ← useNativeFrontend then
    let read name path := readNativeModule path (digests.lookup name) collectConstructorOffsets
    return .native (← IO.asTask (readNativeProviders root requests read) Task.Priority.dedicated)
  let names := work / "requests.json"
  let output := work / "providers.json"
  let expected := work / "digests.json"
  IO.FS.writeFile names (toJson requests).compress
  IO.FS.writeFile expected (Json.mkObj (digests.map fun (name, digest) => (name, .str digest))).compress
  return .acorn { run := ← startJavascript #["--read-modules"] #[root, names, output, expected], output }

open ESTree.StandInSummary (Summary)

/-- Stand-in interface reads in flight. -/
inductive SummaryRead where
  | acorn (read : FrontendRead)
  | native (task : Task (Except IO.Error (Std.TreeMap String Summary)))

def SummaryRead.cancel : SummaryRead → IO Unit
  | .acorn read => read.run.cancel
  | .native task => IO.cancel task

/-- Summarize requests for opaque stand-ins alongside any full module reads. -/
def startSummarizeModules (root work : System.FilePath) (requests : Array String) : IO SummaryRead := do
  let native ← match ← IO.getEnv "DEBUNDLE_LEAN_STAND_IN_FRONTEND" with
    | none => useNativeFrontend
    | some "acorn" => pure false
    | some "native" => pure true
    | some value =>
      throw (IO.userError s!"unknown DEBUNDLE_LEAN_STAND_IN_FRONTEND '{value}' (expected acorn or native)")
  if native then
    let read _ path := do
      let parsed ← NativeJs.readModule path
      IO.ofExcept ((ESTree.StandInSummary.summarize parsed.program parsed.writtenImports.toList).mapError
        fun why => s!"{path}: {why}")
    let summarize := do
      try
        readNativeProviders root requests read
      catch
        | .noFileOrDirectory path _ _ =>
          throw (IO.userError s!"JavaScript frontend failed: ENOENT: no such file or directory, lstat '{path}'")
        | error => throw (IO.userError s!"JavaScript frontend failed: {error}")
    return .native (← IO.asTask summarize Task.Priority.dedicated)
  let names := work / "stand-in-requests.json"
  let output := work / "stand-ins.json"
  IO.FS.writeFile names (toJson requests).compress
  return .acorn { run := ← startJavascript #["--summarize-modules"] #[root, names, output], output }

/-- The summaries by module path, with decoding errors retained until the graph needs the module. -/
def SummaryRead.finishSummaries : SummaryRead → IO (Std.TreeMap String (Except String Summary))
  | .acorn read => do
    read.run.finish
    let modules ← IO.ofExcept ((← readJson read.output).getObj?)
    return Std.TreeMap.ofList (modules.toList.map fun (name, value) => (name, Summary.fromAcorn name value))
  | .native task => do
    let modules ← IO.ofExcept task.get
    return modules.map fun _ summary => .ok summary

def readModules (root work : System.FilePath) (requests : Array String) : IO ESTree.Files := do
  let files ← (← startReadModules root work requests []).finish
  return files.map fun _ parsed => parsed.program

/-- Preserve module headers and use the same ordered declaration units as the linker. -/
private def unitProgram (program : ESTree.Program) : Except String ESTree.Program := do
  return { program with body := ← ESTreeUnits.nodes program }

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
  input : System.FilePath
  work : System.FilePath
  sourceNodes : Array ESTree.TopLevel := #[]
  constructorOffsets : Option (Array Nat) := none
  /-- An unchanged input module is staged and compared byte for byte. Its
`programs` entry is the annotated ESTree parsed from `source`, which stands for
the reread file: the frontend parses equal bytes to equal trees. -/
  verbatim : Bool := false
  /-- Import writes from native resolution, reusable after verifying the verbatim bytes. -/
  writtenImports : Option (List String) := none
  /-- A verbatim module the checker modeled as an opaque stand-in from a
  summary of the same bytes; the frontend only compares its bytes. -/
  standIn : Bool := false
  /-- Printed names of renamed module-scope bindings, `(identity, display)`.
  `programs` already spells them; the printer also rewrites them in the
  source text it copies for callables. -/
  renames : List (String × String) := []
  /-- `ESTree.OutputCheck.parseOriginal` of a source, started early: used for this part when
  its text is `source`. -/
  parsed : Option (String × Task (Except String NativeJs.ResolvedProgram)) := none

/-- The reread output modules, by path, with their declaration units as the body. -/
structure Readback where
  directory : System.FilePath
  files : ESTree.Files
  /-- Imported bindings each module assigns, which `module_io.mjs` records apart from the ESTree. -/
  writtenImports : Std.TreeMap String (List String)
  constructorOffsets : Std.TreeMap String (Array Nat) := {}

private def renamesJson (renames : List (String × String)) : Json :=
  Json.mkObj (renames.map fun (identity, display) => (identity, Json.str display))

/-- Reparse the output tree and check its syntax and scope annotations. -/
private def compareDirectory (parts : List (OutputPart × Option System.FilePath)) (dir work : System.FilePath) :
    IO Readback := do
  let manifest := work / "deployment-programs.json"
  let descriptors :=
    parts.map fun (part, programsFile) =>
      -- The frontend reads only the names of a verbatim part's modules, and a
      -- changed part's programs from the manifest it printed.
      let programs :=
        match programsFile with
        | some file => [("programsFile", toJson file.toString)]
        | none => [("programs", Json.mkObj (part.programs.keys.map (·, Json.null)))]
      Json.mkObj (programs ++ [("source", toJson part.source), ("verbatim", toJson part.verbatim),
        ("reuseInputFacts", toJson (part.verbatim && part.writtenImports.isSome)),
        ("standIn", toJson part.standIn), ("renames", renamesJson part.renames)])
  IO.FS.writeFile manifest (Json.mkObj [("parts", toJson descriptors)]).compress
  let checked := work / "checked-output.json"
  javascript #["--check-output"] #[manifest, dir, checked]
  let observed ← readJson checked
  let files ← IO.ofExcept (observed.getObjVal? "files" >>= Json.getObj?)
  -- The frontend returns only the reread facts a verbatim input's tree lacks.
  let planned : Std.TreeMap String (ParsedModule × Bool) :=
    parts.foldl (init := {}) fun acc (part, _) =>
      part.programs.foldl (init := acc) fun acc name program =>
        acc.insert name ({ program, writtenImports := part.writtenImports }, part.verbatim)
  IO.ofExcept <| files.foldlM (init := { directory := dir, files := {}, writtenImports := {} }) fun acc name ast => do
    let some (expected, verbatim) := planned.get? name | throw s!"unexpected output module {name}"
    let read : Except String (ESTree.Program × List String) := do
      if verbatim then
        if let some written := expected.writtenImports then return (expected.program, written)
        let hashbang ← (ast.getObjVal? "hashbang").toOption.mapM (·.getStr?)
        return ({ expected.program with hashbang }, ← ast.getObjValAs? (List String) "writtenImports")
      let program ← ESTree.Decode.program ast
      ESTree.OutputCheck.compareNestedBindings expected.program program
      return (program, ← ast.getObjValAs? (List String) "writtenImports")
    let (program, written) ← read.mapError fun why => s!"{name}: {why}"
    let program ← (unitProgram program).mapError fun why => s!"{name}: {why}"
    return { acc with files := acc.files.insert name program, writtenImports := acc.writtenImports.insert name written }

private partial def modulePaths (dir : System.FilePath) (parentPath : String) : IO (List String) := do
  let mut names := []
  for entry in ← dir.readDir do
    let name := parentPath ++ entry.fileName
    match (← entry.path.symlinkMetadata).type with
    | .dir => names := (← modulePaths entry.path (name ++ "/")) ++ names
    | .file => names := name :: names
    | _ => throw (IO.userError s!"expected a regular module file at {entry.path}")
  return names

private def compareNativeDirectory
    (parts : List (OutputPart × Thunk (Except String ESTree.OutputCheck.Original)))
    (dir : System.FilePath) (collectConstructorOffsets : Bool := false) : IO Readback := do
  unless (← dir.symlinkMetadata).type == .dir do
    throw (IO.userError s!"expected a module directory at {dir}")
  let wanted := (parts.flatMap (·.1.programs.keys)).mergeSort (· ≤ ·)
  let actual := (← modulePaths dir "").mergeSort (· ≤ ·)
  unless wanted == actual do
    let missing := wanted.filter fun name => !actual.contains name
    let unexpected := actual.filter fun name => !wanted.contains name
    let details := (if missing.isEmpty then [] else ["missing: " ++ ", ".intercalate missing]) ++
      (if unexpected.isEmpty then [] else ["unexpected: " ++ ", ".intercalate unexpected])
    throw (IO.userError ("output module set differs; " ++ "; ".intercalate details))
  let mut readback : Readback := { directory := dir, files := {}, writtenImports := {} }
  for (part, original) in parts do
    let original ← if part.verbatim then pure none else some <$> IO.ofExcept original.get
    for (name, planned) in part.programs.toList do
      let path := dir / name
      if part.verbatim then
        unless (← IO.FS.readBinFile path) == part.source.toUTF8 do
          throw (IO.userError s!"unchanged module {name} differs from its input")
      let (parsed, siteOffsets) : NativeJs.ResolvedProgram × Option (Array Nat) ←
        match part.verbatim, part.standIn, part.writtenImports with
        | true, true, _ => pure ({ program := planned, writtenImports := #[] }, none)
        | true, false, some written => pure ({ program := planned, writtenImports := written.toArray }, none)
        | true, false, none => pure (← IO.ofExcept (NativeJs.resolveSource part.source), none)
        | false, _, _ =>
          if collectConstructorOffsets then
            let parsed ← NativeJs.readModuleWithConstructorOffsets path
            pure (parsed.resolved, some parsed.constructorOffsets)
          else
            pure (← NativeJs.readModule path, none)
      if let some original := original then
        IO.ofExcept <| (ESTree.OutputCheck.compare original planned parsed.program).mapError fun why =>
          s!"output module {name} differs from its generated ESTree: {why}"
      let program ← IO.ofExcept (unitProgram parsed.program)
      let constructorOffsets := match siteOffsets with
        | some offsets => readback.constructorOffsets.insert name offsets
        | none => readback.constructorOffsets
      readback := { readback with
                    files := readback.files.insert name program
                    constructorOffsets
                    writtenImports := readback.writtenImports.insert name parsed.writtenImports.toList }
  return readback

/-- The audit compares final verdicts before publication, including certificate and import-write checks. -/
private def auditOutput {α : Type} (reference candidate : IO (Except CertificationRefusal α)) :
    IO (Except CertificationRefusal α) := do
  let actual ← candidate.toBaseIO
  let expected ← reference.toBaseIO
  let refusal : Except IO.Error (Except CertificationRefusal α) → Option String
    | .error error => some (toString error)
    | .ok (.error error) => some error.reason
    | .ok (.ok _) => none
  let expectedRefusal := refusal expected
  let actualRefusal := refusal actual
  unless expectedRefusal.isSome == actualRefusal.isSome do
    throw (IO.userError s!"output verifier disagrees: Acorn {expectedRefusal.getD "accepted"}; Lean {actualRefusal.getD "accepted"}")
  IO.ofExcept expected

private def stageModule (stage : System.FilePath) (name text : String) : IO Unit := do
  let file := stage / name
  IO.FS.createDirAll (file.parent.getD stage)
  IO.FS.writeFile file text

/-- Verify every staged module before publishing the directory by rename. -/
def certifyOutput {α : Type} (parts : List OutputPart) (out work : System.FilePath)
    (checkOnly timings : Bool) (check : Readback → IO (Except CertificationRefusal α))
    (checkPhase : Option String := none) (preferNative := false) (nativePrinter := false)
    (finalizeStage : System.FilePath → IO Unit := fun _ => pure ()) (collectConstructorOffsets := false) :
    IO (Except CertificationRefusal α) := do
  let names := parts.flatMap (·.programs.keys)
  IO.ofExcept (EsmSplit.validateModulePaths names)
  unless names.Nodup do
    throw (IO.userError "output module path collision")
  -- The printer and the output comparison share each part's parsed source.
  let originals := parts.map fun part => (part, Thunk.mk fun _ =>
    ESTree.OutputCheck.originalOf part.source part.renames fun _ =>
      match part.parsed with
      | some (text, task) => if text == part.source then task.get
        else ESTree.OutputCheck.parseOriginal part.source
      | none => ESTree.OutputCheck.parseOriginal part.source)
  let routes := Std.HashSet.ofList names
  for name in names do
    let mut ancestor := ""
    for segment in (name.splitOn "/").dropLast do
      ancestor := if ancestor.isEmpty then segment else ancestor ++ "/" ++ segment
      if routes.contains ancestor then
        throw (IO.userError s!"output module {name} crosses output file {ancestor}")
  let audit := (← IO.getEnv "DEBUNDLE_LEAN_OUTPUT_AUDIT") == some "1"
  let native ←
    match ← IO.getEnv "DEBUNDLE_LEAN_OUTPUT_FRONTEND" with
    | none => if preferNative && !audit then useNativeFrontend else pure false
    | some "acorn" => pure false
    | some "native" => pure true
    | some value =>
      throw (IO.userError s!"unknown DEBUNDLE_LEAN_OUTPUT_FRONTEND '{value}' (expected acorn or native)")
  -- Only the Node printer or the Acorn verifier needs serialized programs.
  let needsManifests := !native || (!checkOnly && !nativePrinter)
  let manifests ← originals.zipIdx.mapM fun ((part, original), i) => do
    if part.verbatim || !needsManifests then return (part, original, none)
    let file := part.work / s!"output-programs-{i}.json"
    IO.FS.writeFile file (ESTree.Encode.files part.programs).compress
    return (part, original, some file)
  let checkWithTimings observed :=
    match checkPhase with
    | some phase => timePhase timings phase fun _ => check observed
    | none => check observed
  let verifyWith (read : IO Readback) := do
    let observed ← timePhase timings "output_comparison" fun _ => read
    checkWithTimings observed
  let verify dir := do
    let leanRead := compareNativeDirectory originals dir collectConstructorOffsets
    if native then return ← verifyWith leanRead
    let manifests := manifests.map fun (part, _, file) => (part, file)
    let reference := verifyWith (compareDirectory manifests dir work)
    if audit then auditOutput reference (leanRead >>= check)
    else reference
  let some outputName := out.fileName | throw (IO.userError "expected an output directory name")
  let parent := out.parent.getD "."
  unless checkOnly do
    IO.FS.createDirAll parent
  -- Resolve symlinks before Node joins paths. Its lexical normalization of
  -- '..' can otherwise select a different parent than the filesystem does.
  let parent ← IO.FS.realPath parent
  let out := parent / outputName
  if checkOnly then
    return ← verify out
  let stage := parent / (".split-proof-" ++ work.fileName.get!)
  IO.FS.createDir stage
  let promoted ← IO.mkRef false
  try
    timePhase timings "output_staging" fun _ => do
        for (part, original, manifest) in manifests do
          if part.verbatim then
            let [name] := part.programs.keys |
              throw (IO.userError "expected one module for a verbatim source")
            stageModule stage name part.source
          else if nativePrinter then
            let original ← IO.ofExcept original.get
            for (name, program) in part.programs.toList do
              let text ← IO.ofExcept ((ESTree.Print.program original program).mapError fun why =>
                s!"printing {name}: {why}")
              stageModule stage name text
          else
            let some manifest := manifest | throw (IO.userError "missing program manifest for Node printing")
            let renames : System.FilePath := ⟨manifest.toString ++ ".renames.json"⟩
            IO.FS.writeFile renames (renamesJson part.renames).compress
            javascript #["--print"] #[manifest, stage, part.input, renames]
    let result ← verify stage
    if result.isOk then
      timePhase timings "output_publication" fun _ => do
        finalizeStage stage
        IO.FS.rename stage out
        promoted.set true
    return result
  finally
    unless ← promoted.get do
      match ← stage.symlinkMetadata.toBaseIO with
      | .ok metadata =>
        if metadata.type == .dir then IO.FS.removeDirAll stage
      | .error (.noFileOrDirectory ..) => pure ()
      | .error error => throw error

end EsmSplit.ModuleFiles
