import EsmSplit.ESTreeUnits
import EsmSplit.ModulePath

namespace EsmSplit.SplitFiles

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
    match ← IO.getEnv "SPLIT_PROOF_MODULE_IO" with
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

def loadProgram (path work : System.FilePath) (validateSnapshot : Bool)
    (sourceHash : Option String := none) : IO Json := do
  if path.extension == some "js" || path.extension == some "mjs" then
    let parsed := work / "source.json"
    let flags := sourceHash.elim #["--parse"] fun digest => #["--parse-sha256", digest]
    javascript flags #[path, parsed]
    return ← readJson parsed
  if sourceHash.isSome then
    throw (IO.userError "resolved placements require JavaScript source bytes")
  if validateSnapshot then
    let parsed := work / "source.json"
    javascript #["--load-input"] #[path, parsed]
    return ← readJson parsed
  let program ← readJson path
  match program.getObjVal? "annotationVersion" with
  | .ok v =>
    unless v == toJson 2 do
      throw (IO.userError s!"unsupported annotationVersion: {v}")
    return program
  | .error _ =>
    let upgraded := work / "upgraded.json"
    javascript #["--load-input"] #[path, upgraded]
    readJson upgraded

def writeProgramManifest (programs : Json) (work : System.FilePath) : IO System.FilePath := do
  let manifest := work / "output-programs.json"
  IO.FS.writeFile manifest programs.compress
  return manifest

/-- Parsing of requested modules, in flight. -/
structure ModuleRead where
  run : FrontendRun
  output : System.FilePath

/-- Start parsing `requests` under `root`. The work files are reused by the next
read, so finish one read before starting another. -/
def startReadModules (root work : System.FilePath) (requests : Array String) : IO ModuleRead := do
  let names := work / "requests.json"
  let output := work / "providers.json"
  IO.FS.writeFile names (toJson requests).compress
  return { run := ← startJavascript #["--read-modules"] #[root, names, output], output }

def ModuleRead.finish (read : ModuleRead) : IO Json := do
  read.run.finish
  readJson read.output

def readModules (root work : System.FilePath) (requests : Array String) : IO Json := do
  (← startReadModules root work requests).finish

/-- Preserve module headers and compare the same ordered declaration units used by the linker. -/
private def unitProgram (ast : Json) : Except String Json := do
  let units ← ESTreeUnits.nodes ast
  return .obj ((← ast.getObj?).insert "body" (.arr units))

/-- Publication renames a sibling staging directory onto this path. Trailing separators and `.`
segments name the same directory. A path without a final directory name has no parent to stage in. -/
def outputDirectory (out : System.FilePath) : Except String System.FilePath := do
  let parts := ((out.toString.splitOn "/").reverse.dropWhile fun p => p.isEmpty || p == ".").reverse
  let dir : System.FilePath := ⟨"/".intercalate parts⟩
  unless dir.fileName.isSome do
    throw s!"output path {out} must end in a directory name"
  return dir

structure OutputPart where
  programs : Json
  source : String
  input : System.FilePath
  work : System.FilePath
  /-- An unchanged input module is staged and compared byte for byte. Its
`programs` entry is the annotated ESTree parsed from `source`, which stands for
the reread file: the frontend parses equal bytes to equal trees. -/
  verbatim : Bool := false

/-- Reparse the output tree and check its syntax and scope annotations. -/
private def compareDirectory (parts : List OutputPart) (dir work : System.FilePath) : IO Json := do
  let manifest := work / "deployment-programs.json"
  let descriptors ← IO.ofExcept <| parts.mapM fun part => do
    -- The frontend reads only the names of a verbatim part's modules.
    let programs ← if part.verbatim then
        pure (Json.mkObj ((← part.programs.getObj?).toList.map fun (name, _) => (name, Json.null)))
      else pure part.programs
    return Json.mkObj [("programs", programs), ("source", toJson part.source),
      ("verbatim", toJson part.verbatim)]
  IO.FS.writeFile manifest (Json.mkObj [("parts", toJson descriptors)]).compress
  let checked := work / "checked-output.json"
  javascript #["--check-output"] #[manifest, dir, checked]
  let observed ← readJson checked
  for pair in ← IO.ofExcept (observed.getObjValAs? (Array Json) "grouped") do
    let name ← IO.ofExcept (pair.getObjValAs? String "name")
    let planned ← IO.ofExcept (pair.getObjVal? "planned" >>= unitProgram)
    let actual ← IO.ofExcept (pair.getObjVal? "observed" >>= unitProgram)
    unless planned == actual do
      throw (IO.userError s!"output module {name} differs from its generated ESTree")
  let mut files ← IO.ofExcept (observed.getObjVal? "files" >>= Json.getObj?)
  -- The frontend returns only the reread facts a verbatim input's tree lacks.
  for part in parts.filter (·.verbatim) do
    for (name, ast) in (← IO.ofExcept part.programs.getObj?).toList do
      let some facts := files.get? name | throw (IO.userError s!"output module {name} was not reread")
      files := files.insert name (ast.mergeObj facts)
  return Json.mkObj
      (←
        files.toList.mapM fun (name, ast) => do
            return (name, ← IO.ofExcept (unitProgram ast)))

/-- Verify every staged module before publishing the directory by rename. -/
def certifyOutput {α : Type} (parts : List OutputPart) (out work : System.FilePath)
    (checkOnly timings : Bool) (check : Json → IO (Except CertificationRefusal α)) :
    IO (Except CertificationRefusal α) := do
  let groups ←
    IO.ofExcept <|
        parts.mapM fun part => do
          return (← part.programs.getObj?).toList.map Prod.fst
  let names := groups.flatten
  IO.ofExcept (EsmSplit.validateModulePaths names)
  unless names.Nodup do
    throw (IO.userError "output module path collision")
  let routes := Std.HashSet.ofList names
  for name in names do
    let mut ancestor := ""
    for segment in (name.splitOn "/").dropLast do
      ancestor := if ancestor.isEmpty then segment else ancestor ++ "/" ++ segment
      if routes.contains ancestor then
        throw (IO.userError s!"output module {name} crosses output file {ancestor}")
  let verify dir := do
    let observed ←
      timePhase timings "output_comparison" fun _ =>
          compareDirectory parts dir work
    check observed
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
        for part in parts do
          if part.verbatim then
            let [(name, _)] := (← IO.ofExcept part.programs.getObj?).toList |
              throw (IO.userError "expected one module for a verbatim source")
            let file := stage / name
            IO.FS.createDirAll (file.parent.getD stage)
            IO.FS.writeFile file part.source
          else
            let manifest ← writeProgramManifest part.programs part.work
            javascript #["--print"] #[manifest, stage, part.input]
    let result ← verify stage
    if result.isOk then
      timePhase timings "output_publication" fun _ => do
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

end EsmSplit.SplitFiles
