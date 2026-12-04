import EsmSplit.Approaches.Operations.Graph
import EsmSplit.Approaches.Operations.Move
import EsmSplit.Approaches.Operations.Resolved
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.ESTreeEmit
import EsmSplit.ESTreeUnits
import EsmSplit.SplitFiles

open Lean (Json)
open EsmSplit.SplitFiles

namespace EsmSplit.Approaches.Operations

private def operation (json : Json) : Except String Operation := do
  match json.getObjValAs? String "op" with
  | .ok "rename" =>
    return .rename {
      module := ← json.getObjValAs? String "module"
      binding := ← json.getObjValAs? String "binding"
      to := ← json.getObjValAs? String "to" }
  | .ok "move" | .error _ => pure ()
  | .ok other => throw s!"unknown operation `{other}`"
  let source ← json.getObjValAs? String "source"
  let target ← json.getObjValAs? String "target"
  let units ← json.getObjValAs? (List Nat) "units"
  let importOrder ←
    match json.getObjVal? "importOrder" with
    | .ok value => value.getArr? >>= (·.toList.mapM (·.getStr?))
    | .error _ => pure []
  return .move { source, target, units, importOrder }

private def verdict (status : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("status", .str status) :: fields)

private def operations (json : Json) : Except String (List Operation) := do
  let .arr rows := json | throw "expected a JSON array of operations"
  if rows.isEmpty then throw "expected at least one operation"
  rows.toList.zipIdx.mapM fun (item, i) =>
    (operation item).mapError fun why => s!"operation {i + 1}: {why}"

/-- The import-free constructor has no template registry. A source with tagged
template sites takes the one-file graph route, which installs one. `nodes` are
the units of the input at path `name`; units that use `import()` or
`import.meta` stay in it. -/
private def standalone? (name : String) (nodes : Array ESTree.TopLevel) (requests : List Operation) :
    Except String (Option (CoreJS.LinkedInput.DecodedSource × LocationUses)) := do
  let first :: _ := requests | throw "expected at least one operation"
  let uses ← LocationUses.scan [(name, nodes)]
  if uses.dependent && first.module != name then
    throw s!"the operation module `{first.module}` must name the input `{name}`, which uses import() or import.meta"
  let source ← CoreJS.LinkedInput.decodeOperationsSourceNodes nodes first.module
  return if source.hasTemplates then none else some (source, uses)

/-- `existing` is as for `checkedGraph`. Renames change only the display
table of the input's bindings, which is returned beside the program. -/
private def checked (source : CoreJS.LinkedInput.DecodedSource × LocationUses)
    (requests : List Operation) (existing : List String) : Except String (CoreJS.Program × Renames) := do
  let (source, uses) := source
  let facts := RenameFacts.ofNodes source.nodes
  let mut state ← initialDecoded source
  let mut renames : Renames := []
  for (operation, i) in requests.zipIdx do
    match operation with
    | .move request =>
      state ← (do
        uses.checkTarget existing request.target
        applyChecked state request).mapError fun why => s!"operation {i + 1}: {why}"
    | .rename op =>
      let identity ← (do
        let some current := state.program.find op.module |
          throw s!"the rename module `{op.module}` does not name a current module"
        op.check facts renames fun unit => current.body.any (·.1 == unit)).mapError
          fun why => s!"operation {i + 1}: {why}"
      renames := renames.set identity op.to
  return (state.program, renames)

/-- `pinned` names the original modules, which keep their paths and may hold
units that use `import()` or `import.meta`. `restore` maps the spellings of a reread module back to binding identities
(`restoreProgram`) before its CoreJS is compared with `program`. -/
private def publish (parts : List OutputPart) (nodes : CoreJS.LinkedInput.OriginalUnits) (out work : System.FilePath)
    (program : CoreJS.Program) (restore : String → ESTree.Program → ESTree.Program)
    (pinned : List String := []) (standIns : List CoreJS.Module := []) :
    IO Unit := do
  let result ← certifyOutput parts out work false false fun readback => do
    let files := readback.files.foldl (init := {}) fun (files : ESTree.Files) name p =>
      files.insert name (restore name p)
    let verified : Except String Unit := do
      CoreJS.ConstructedOutput.checkNoWrittenImports readback.writtenImports
      let _ ← CoreJS.ConstructedOutput.checkConstructedOutput files program .openWorldReferences
        (sourceNodes := some nodes) (pinned := pinned) (standIns := standIns)
      return ()
    pure (verified.mapError fun reason => { reason })
  if let .error refusal := result then throw (IO.userError refusal.reason)

/-- Read a layer of newly encountered dependencies at a time. Requests come
from the parsed modules. A shared dependency or cycle never causes a reread.
The frontend parses the next layer while this one decodes; a decoding refusal
stops it. With `standIns`, a dependency that no operation names as its source
is summarized and becomes an opaque stand-in instead. The frontend refuses a
module whose bytes differ from its SHA-256 in `digests`. -/
private def discover (entry : GraphModule) (deps : List String) (root work : System.FilePath)
    (standIns : Bool) (sources : List String) (digests : List (String × String)) : IO GraphInput := do
  let mut result : GraphInput := {}
  let mut seen := ({} : Std.HashSet String).insert entry.name
  let mut layer := #[entry]
  let mut pending := deps
  repeat
    let mut names := #[]
    let mut summarized := #[]
    for name in pending do
      unless seen.contains name do
        seen := seen.insert name
        if standIns && !sources.contains name then summarized := summarized.push name
        else names := names.push name
    let reading ← if names.isEmpty then pure none else some <$> startReadModules root work names digests
    let summarizing ← if summarized.isEmpty then pure none
      else some <$> startSummarizeModules root work summarized
    let cancel := do
      if let some read := reading then read.run.cancel
      if let some read := summarizing then read.run.cancel
    try
      for file in layer do
        result ← IO.ofExcept (result.push file)
    catch error =>
      cancel
      throw error
    if reading.isNone && summarizing.isNone then break
    layer := #[]
    pending := []
    if let some read := summarizing then
      -- The summary run has ended, so only the parse run may still need stopping.
      try
        let summaries ← read.finishSummaries
        for name in summarized do
          let some summary := summaries.get? name |
            throw (IO.userError s!"missing summarized module {name}")
          let (next, dependencies) ← IO.ofExcept (result.pushStandIn name summary)
          result := next
          pending := dependencies ++ pending
      catch error =>
        if let some read := reading then read.run.cancel
        throw error
    if let some read := reading then
      let files ← read.finish
      for name in names do
        let some ast := files.get? name | throw (IO.userError s!"missing parsed module {name}")
        let file ← IO.ofExcept (GraphModule.fromAST name ast)
        let dependencies ← IO.ofExcept (file.dependencies.mapError fun why => s!"{name}: {why}")
        pending := dependencies ++ pending
        layer := layer.push file
  return result

/-- Check `requests` against the graph read from entry `name` and publish the result to `out`. -/
private def publishGraph (name : String) (files : GraphInput) (requests : List Operation)
    (existing : List String) (out work : System.FilePath) : IO CoreJS.Program := do
  let graph ← IO.ofExcept (checkedGraph name files requests existing)
  let mut parts := #[]
  for (part, i) in graph.parts.zipIdx do
    let file := part.file
    let verbatim := part.modules.length == 1
    let input := work / s!"original-{i}.mjs"
    let programs ← if verbatim then pure ((∅ : ESTree.Files).insert file.name file.ast)
      else do
        IO.FS.writeFile input file.source
        IO.ofExcept (ESTreeEmit.corePrograms ⟨file.name, part.modules⟩ graph.nodes file.source (some file.name)
          part.renames.display)
    parts := parts.push
      ({ programs, source := file.source, input, work, verbatim, standIn := part.standIn, renames := part.renames } :
        OutputPart)
  let paths := graph.parts.toArray.flatMap fun part => part.file.nodes.map fun _ => part.file.name
  let restore (module : String) (p : ESTree.Program) : ESTree.Program :=
    match graph.parts.find? (·.modules.any (·.name == module)) with
    | some part =>
      restoreProgram part.renames.restore
        (fun name => name != part.file.name && part.modules.any (·.name == name)) module p
    | none => p
  publish parts.toList { nodes := graph.nodes, paths } out work graph.program restore (graph.parts.map (·.file.name))
    (graph.parts.filterMap fun part => if part.standIn then some part.original else none)
  return graph.program

private def runSource (path out work : System.FilePath) (requests : List Operation) (standIns : Bool) :
    IO CoreJS.Program := do
  let source ← IO.FS.readFile path
  let input := work / "input.mjs"
  IO.FS.writeFile input source
  let ast ← loadProgram input work true
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let entry ← IO.ofExcept (GraphModule.fromAST name ast)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  let root := path.parent.getD "."
  let targets := requests.filterMap fun | .move request => some request.target | .rename _ => none
  let existing ← targets.filterM fun (target : String) => (root / target).pathExists
  if deps.isEmpty then
    if let some decoded ← IO.ofExcept (standalone? name entry.nodes requests) then
      let (program, renames) ← IO.ofExcept (checked decoded requests existing)
      let programs ← IO.ofExcept (ESTreeEmit.corePrograms program entry.nodes source (some name) renames.display)
      let worker (module : String) := module != name && (program.find module).isSome
      publish [{ programs, source, input, work, renames }] (.single name entry.nodes) out work program
        (restoreProgram renames.restore worker) [name]
      return program
  IO.ofExcept (validateModulePaths [name])
  let files ← discover entry deps root work standIns (requests.map (·.module)) []
  publishGraph name files requests existing out work

/-- Moves from resolver exports (`Resolved.moves`); `chunks` pairs each export
with its chunk's module path relative to the entry. `moves` receives the
converted moves before they are checked. -/
private def runResolved (path out work : System.FilePath) (chunks : List (String × Json))
    (excluded : List (String × String)) (standIns : Bool) (moves : IO.Ref (List Resolved.Move)) :
    IO CoreJS.Program := do
  let chunks ← IO.ofExcept (chunks.mapM fun (file, placement) => do
    return (← placement.getObjValAs? String "chunk_id", file, placement))
  let digests ← IO.ofExcept (chunks.mapM fun (_, file, placement) => do
    return (file, ← placement.getObjValAs? String "source_sha256"))
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let input := work / "input.mjs"
  IO.FS.writeFile input (← IO.FS.readFile path)
  let entry ← IO.ofExcept (GraphModule.fromAST name (← loadProgram input work true (digests.lookup name)))
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  IO.ofExcept (validateModulePaths [name])
  let root := path.parent.getD "."
  let files ← discover entry deps root work standIns (chunks.map (·.2.1)) digests
  let resolved ← IO.ofExcept (Resolved.moves files chunks excluded)
  moves.set resolved
  let requests := resolved.map (·.operation)
  let existing ← requests.filterM fun request => (root / request.target).pathExists
  publishGraph name files (requests.map .move) (existing.map (·.target)) out work

/-- Resolved-mode options: resolver outputs, `ID=MODULE` bindings of each chunk ID
to its module path relative to the entry, and `(chunk ID, owner)` pairs to leave
unmoved. -/
private structure ResolvedArgs where
  placements : Array String := #[]
  chunks : Array String := #[]
  excluded : Array (String × String) := #[]

private partial def resolvedArgs (acc : ResolvedArgs) : List String → Except String (ResolvedArgs × List String)
  | "--placements" :: file :: rest => resolvedArgs { acc with placements := acc.placements.push file } rest
  | "--chunk" :: id :: rest => resolvedArgs { acc with chunks := acc.chunks.push id } rest
  | "--exclude" :: pair :: rest =>
    match pair.splitOn "::" with
    | [chunk, owner] => resolvedArgs { acc with excluded := acc.excluded.push (chunk, owner) } rest
    | _ => throw s!"expected --exclude CHUNK::OWNER, got {pair}"
  | rest => pure (acc, rest)

private def usage : String :=
  "usage: operations [--lower-all] SOURCE.js OPERATION.json OUT, operations AST.json OPERATION.json, or " ++
    "operations [--lower-all] (--placements RESOLVED.json)+ (--chunk ID=MODULE)+ (--exclude ID::OWNER)* ENTRY.js OUT"

def main (args : List String) : IO UInt32 := do
  let moves ← IO.mkRef ([] : List Resolved.Move)
  let report (fields : List (String × Json)) : IO (List (String × Json)) := do
    let converted ← moves.get
    return if converted.isEmpty then fields else fields ++ [("moves", .arr (converted.map (·.toJson)).toArray)]
  try
    -- Graph dependencies that no operation names as a source are read as
    -- opaque stand-ins (`CoreJS.StandIn`); `--lower-all` lowers them instead.
    let (standIns, args) := match args with
      | "--lower-all" :: rest => (false, rest)
      | _ => (true, args)
    if args.head? == some "--placements" then
      let (options, rest) ← IO.ofExcept (resolvedArgs {} args)
      let [entry, out] := rest | throw (IO.userError usage)
      let mut bound : Std.HashMap String String := {}
      for pair in options.chunks do
        let [id, file] := pair.splitOn "=" | throw (IO.userError s!"expected --chunk ID=MODULE, got {pair}")
        if bound.contains id then throw (IO.userError s!"chunk {id} is bound twice")
        bound := bound.insert id file
      let mut chunks := #[]
      for file in options.placements do
        for placement in (← IO.ofExcept (Resolved.exports (← readJson file))) do
          let id ← IO.ofExcept (placement.getObjValAs? String "chunk_id")
          let some module := bound[id]? | throw (IO.userError s!"{file}: chunk {id} has no --chunk binding")
          if chunks.any (·.1 == module) then throw (IO.userError s!"chunk {id} is resolved twice")
          chunks := chunks.push (module, placement)
      unless bound.size == chunks.size do
        throw (IO.userError "a --chunk binding names no resolved chunk")
      let outDir ← IO.ofExcept (outputDirectory out)
      let program ← IO.FS.withTempDir fun work =>
        runResolved entry outDir work chunks.toList options.excluded.toList standIns moves
      IO.println (verdict "accepted"
        (← report [("modules", Lean.toJson (program.modules.map (·.name)))])).compress
      return 0
    let (sourcePath, operationPath, output) ←
      match args with
      | [ast, op] => pure (ast, op, none)
      | [js, op, out] => pure (js, op, some out)
      | _ => throw (IO.userError usage)
    let requests ← IO.ofExcept (operations (← readJson operationPath))
    let program ← IO.FS.withTempDir fun work => do
      match output with
      | none =>
        let ast ← readProgram sourcePath
        let nodes ← IO.ofExcept (ESTreeUnits.nodes ast)
        let some first := requests.head? | throw (IO.userError "expected at least one operation")
        -- Without a deployment, the first operation's module names the input.
        match ← IO.ofExcept (standalone? first.module nodes requests) with
        | some decoded => return (← IO.ofExcept (checked decoded requests [])).1
        | none =>
          let file ← IO.ofExcept (GraphModule.fromAST first.module ast)
          let input ← IO.ofExcept (({} : GraphInput).push file)
          return (← IO.ofExcept (checkedGraph first.module input requests)).program
      | some path =>
        let out ← IO.ofExcept (outputDirectory path)
        runSource sourcePath out work requests standIns
    let single := match requests with
      | [.move request] => [("source", Json.str request.source), ("target", Json.str request.target)]
      | _ => []
    IO.println (verdict "accepted" (single ++ [("modules", Lean.toJson (program.modules.map (·.name)))])).compress
    pure 0
  catch e =>
    IO.println (verdict "rejected" (← report [("reason", .str e.toString)])).compress
    pure 1

end EsmSplit.Approaches.Operations

def main (args : List String) : IO UInt32 :=
  EsmSplit.Approaches.Operations.main args
