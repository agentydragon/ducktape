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

/-- Apply operations in order. Without `keepGoing` the first refusal refuses
the log (`applyAll`); with it, refused operations are skipped and returned
(`applyKeepGoing`). -/
private def applyOperations {σ α : Type} (keepGoing : Bool) (step : σ → α → Except String σ) (init : σ)
    (operations : List α) : Except String (σ × List (Nat × String)) :=
  if keepGoing then pure (applyKeepGoing step init operations)
  else return (← applyAll step init operations, [])

/-- One operation on an import-free input. `existing` is as for `checkedGraph`.
Renames change only the display table of the input's bindings, which is kept
beside the proven program. -/
private def checkedStep (uses : LocationUses) (facts : RenameFacts) (existing : List String)
    (state : ProvenCoreJS × Renames) : Operation → Except String (ProvenCoreJS × Renames)
  | .move request => do
    uses.checkTarget existing request.target
    return (← applyChecked state.1 request, state.2)
  | .rename op => do
    let some current := state.1.program.find op.module |
      throw s!"the rename module `{op.module}` does not name a current module"
    let identity ← (op.check facts state.2 fun unit => current.body.any (·.1 == unit)).mapError (·.reason)
    return (state.1, state.2.set identity op.to)

private def checked (intrinsics : List CoreJS.StableIntrinsic)
    (source : CoreJS.LinkedInput.DecodedSource × LocationUses)
    (requests : List Operation) (existing : List String) (keepGoing : Bool) :
    Except String ((CoreJS.Program × Renames) × List (Nat × String)) := do
  let (source, uses) := source
  let ((state, renames), refused) ← applyOperations keepGoing
    (checkedStep uses (RenameFacts.ofNodes source.nodes) existing) (← initialDecoded intrinsics source, []) requests
  return ((state.program, renames), refused)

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

/-- Publish a checked graph to `out`. -/
private def publishGraph (graph : CheckedGraph) (out work : System.FilePath) : IO CoreJS.Program := do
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

/-- `record` receives the refused operations once all are checked, before
anything is published. -/
private def runSource (intrinsics : List CoreJS.StableIntrinsic) (path out work : System.FilePath)
    (requests : List Operation) (standIns keepGoing : Bool) (record : List (Nat × String) → IO Unit) :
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
      let ((program, renames), refused) ← IO.ofExcept (checked intrinsics decoded requests existing keepGoing)
      record refused
      let programs ← IO.ofExcept (ESTreeEmit.corePrograms program entry.nodes source (some name) renames.display)
      let worker (module : String) := module != name && (program.find module).isSome
      publish [{ programs, source, input, work, renames }] (.single name entry.nodes) out work program
        (restoreProgram renames.restore worker) [name]
      return program
  IO.ofExcept (validateModulePaths [name])
  let files ← discover entry deps root work standIns (requests.map (·.module)) []
  let (state, refused) ← IO.ofExcept (applyOperations keepGoing (·.apply · existing)
    (← IO.ofExcept (GraphState.init intrinsics name files)) requests)
  record refused
  publishGraph state.checked out work

/-- A `--keep-going` refusal: the operation's number (from 1), its request and why it was refused. -/
private def refusal (number : Nat) (request : Json) (reason : String) : Json :=
  Json.mkObj [("operation", Lean.toJson number), ("request", request), ("reason", .str reason)]

/-- A refused rename from `--placements`, with its category (`RenameRefusal.Category`). -/
private def renameRefusal (number : Nat) (rename : Resolved.Rename) (why : RenameRefusal) : Json :=
  Json.mkObj [("operation", Lean.toJson number), ("request", rename.toJson), ("reason", .str why.reason),
    ("category", .str why.category.toString)]

/-- What a `--keep-going` run reports before it publishes. -/
private structure KeepGoingReport where
  /-- Numbers (from 1) of the accepted operations. -/
  accepted : List Nat := []
  refused : List Json := []

/-- Moves from resolver exports (`Resolved.moves`); `chunks` pairs each export
with its chunk's module path relative to the entry. Without `keepGoing`,
`moves` receives the converted moves and `renamed` the renames before they are
checked. With it, each move is converted after the previous one is checked
(`Resolved.convert`), so a refused owner's units stay in its chunk exactly as
with `--exclude`; `moves` and `renamed` receive the accepted operations and
`report` the operation numbers and refusals. With `renameMembers`, the members of
the accepted moves are renamed after the last move (`Resolved.renames`). -/
private def runResolved (intrinsics : List CoreJS.StableIntrinsic) (path out work : System.FilePath)
    (chunks : List (String × Json))
    (excluded : List (String × String)) (standIns keepGoing renameMembers : Bool)
    (moves : IO.Ref (List Resolved.Move))
    (renamed : IO.Ref (List Resolved.Rename)) (report : IO.Ref KeepGoingReport) : IO CoreJS.Program := do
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
  -- Targets do not depend on which earlier moves were applied.
  let existing ← (resolved.map (·.operation.target)).filterM fun (target : String) => (root / target).pathExists
  let init ← IO.ofExcept (GraphState.init intrinsics name files)
  -- Every rename names a chunk's binding, so scan each chunk once.
  let chunkFacts : Std.HashMap String RenameFacts := Std.HashMap.ofList <| files.files.toList.filterMap
    fun (file, _, _) => if chunks.any (·.2.1 == file.name) then some (file.name, RenameFacts.ofNodes file.nodes)
      else none
  let facts (file : GraphModule) : RenameFacts :=
    match chunkFacts[file.name]? with
    | some facts => facts
    | none => RenameFacts.ofNodes file.nodes
  let renamesOf (accepted : List Resolved.Move) := if renameMembers then Resolved.renames accepted else []
  let rename (renames : List Resolved.Rename) (state : GraphState) (rename : Resolved.Rename) :
      Except RenameRefusal GraphState := do
    Resolved.distinct renames rename
    state.rename facts rename.operation
  unless keepGoing do
    moves.set resolved
    let renames := renamesOf resolved
    renamed.set renames
    let state ← IO.ofExcept (applyAll (·.apply · existing) init (resolved.map (.move ·.operation)))
    let state ← IO.ofExcept (renames.zipIdx.foldlM (init := state) fun state (next, i) =>
      (rename renames state next).mapError fun (why : RenameRefusal) =>
        s!"operation {resolved.length + i + 1}: {why.reason}")
    return ← publishGraph state.checked out work
  let step (move : Resolved.Move) :
      StateT (GraphState × Array Resolved.Move × KeepGoingReport) (Except String) Bool := do
    let (state, accepted, report) ← get
    let number := report.accepted.length + report.refused.length + 1
    match state.apply (.move move.operation) existing with
    | .ok next =>
      set (next, accepted.push move, { report with accepted := report.accepted ++ [number] })
      return true
    | .error why =>
      set (state, accepted, { report with refused := report.refused ++ [refusal number move.toJson why] })
      return false
  let ((), (state, accepted, checked)) ←
    IO.ofExcept ((Resolved.convert files chunks excluded step).run (init, #[], {}))
  if checked.accepted.isEmpty && !checked.refused.isEmpty then
    report.set checked
    throw (IO.userError "every operation was refused")
  let renames := renamesOf accepted.toList
  let mut state := state
  let mut checked := checked
  let mut kept := #[]
  for request in renames do
    let number := checked.accepted.length + checked.refused.length + 1
    match rename renames state request with
    | .ok next =>
      state := next
      kept := kept.push request
      checked := { checked with accepted := checked.accepted ++ [number] }
    | .error why => checked := { checked with refused := checked.refused ++ [renameRefusal number request why] }
  moves.set accepted.toList
  renamed.set kept.toList
  report.set checked
  publishGraph state.checked out work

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
  "usage: operations [FLAGS] SOURCE.js OPERATION.json OUT, " ++
    "operations [--host-profile NAME] AST.json OPERATION.json, or operations [FLAGS] [--renames=on|off] " ++
    "(--placements RESOLVED.json)+ (--chunk ID=MODULE)+ (--exclude ID::OWNER)* ENTRY.js OUT; " ++
    "FLAGS are --lower-all, --keep-going and --host-profile browser-page"

/-- A named host premise (`--host-profile`): its stable intrinsics enter every
move check as the hypothesis `StableIntrinsic.Worlds`. -/
private structure HostProfileArg where
  profile : CoreJS.HostProfile
  intrinsics : List CoreJS.StableIntrinsic

/-- Only `browser-page` is offered, with the ordered-plan route's stable intrinsic for it. -/
private def hostProfile (name : String) : Except String HostProfileArg := do
  unless name == CoreJS.HostProfile.browserPage.label do
    throw s!"unsupported host profile `{name}` (expected {CoreJS.HostProfile.browserPage.label})"
  return { profile := .browserPage
           intrinsics := (CoreJS.StableIntrinsic.presets.filter (·.1 == .browserPage)).map (·.2) }

/-- The verdict field recording a host profile and the premises it adds. -/
private def HostProfileArg.toJson (arg : HostProfileArg) : Json :=
  Json.mkObj [
    ("name", .str arg.profile.label),
    ("stableIntrinsics", Lean.toJson (arg.intrinsics.map (·.id))),
    ("premises", Lean.toJson (arg.intrinsics.map (·.assumption)))]

/-- Leading flags. -/
private structure Flags where
  standIns : Bool := true
  keepGoing : Bool := false
  /-- `--renames=on|off`, for `--placements` only. -/
  renames : Option Bool := none
  hostProfile : Option HostProfileArg := none

/-- Leading `--lower-all`, `--keep-going`, `--renames=on|off` and
`--host-profile NAME`, in any order. -/
private partial def flags (acc : Flags) : List String → Except String (Flags × List String)
  | "--lower-all" :: rest => flags { acc with standIns := false } rest
  | "--keep-going" :: rest => flags { acc with keepGoing := true } rest
  | "--renames=on" :: rest => flags { acc with renames := some true } rest
  | "--renames=off" :: rest => flags { acc with renames := some false } rest
  | "--host-profile" :: name :: rest => do
    if acc.hostProfile.isSome then throw "--host-profile is given twice"
    flags { acc with hostProfile := some (← hostProfile name) } rest
  | arg :: rest =>
    if arg.startsWith "--renames" then throw s!"expected --renames=on or --renames=off, got {arg}"
    else pure (acc, arg :: rest)
  | [] => pure (acc, [])

/-- Exit codes: 0 when every operation is accepted, 2 when `--keep-going`
published the accepted operations and refused others, 1 when nothing was
published (a refused input, operation log or output, or every operation refused). -/
def main (args : List String) : IO UInt32 := do
  let moves ← IO.mkRef ([] : List Resolved.Move)
  let renamed ← IO.mkRef ([] : List Resolved.Rename)
  let kept ← IO.mkRef ({} : KeepGoingReport)
  -- Graph dependencies that no operation names as a source are read as
  -- opaque stand-ins (`CoreJS.StandIn`); `--lower-all` lowers them instead.
  let (flagged, args) ← match flags {} args with
    | .ok parsed => pure parsed
    | .error why =>
      IO.println (verdict "rejected" [("reason", .str why)]).compress
      return 1
  let { standIns, keepGoing, hostProfile := profile, .. } := flagged
  let intrinsics := (profile.map (·.intrinsics)).getD []
  let report (fields : List (String × Json)) : IO (List (String × Json)) := do
    let fields := match profile with
      | some arg => fields ++ [("hostProfile", arg.toJson)]
      | none => fields
    let converted ← moves.get
    let fields := if converted.isEmpty then fields else fields ++ [("moves", .arr (converted.map (·.toJson)).toArray)]
    let renames ← renamed.get
    let fields := if renames.isEmpty then fields else fields ++ [("renames", .arr (renames.map (·.toJson)).toArray)]
    let checked ← kept.get
    return if keepGoing then
        fields ++ [("accepted", Lean.toJson checked.accepted), ("refused", .arr checked.refused.toArray)]
      else fields
  let finish (fields : List (String × Json)) : IO UInt32 := do
    let refusedAny := !(← kept.get).refused.isEmpty
    IO.println (verdict (if refusedAny then "partial" else "accepted") (← report fields)).compress
    return if refusedAny then 2 else 0
  try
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
      -- Strict runs rename only on request: `RenameOperation.check` refuses
      -- function and class names, which resolver members routinely include.
      let renameMembers := flagged.renames.getD keepGoing
      let program ← IO.FS.withTempDir fun work =>
        runResolved intrinsics entry outDir work chunks.toList options.excluded.toList standIns keepGoing renameMembers
          moves renamed kept
      return ← finish [("modules", Lean.toJson (program.modules.map (·.name)))]
    if flagged.renames.isSome then throw (IO.userError "--renames applies only to --placements")
    let (sourcePath, operationPath, output) ←
      match args with
      | [ast, op] => pure (ast, op, none)
      | [js, op, out] => pure (js, op, some out)
      | _ => throw (IO.userError usage)
    let log ← readJson operationPath
    let requests ← IO.ofExcept (operations log)
    let rows := match log with
      | .arr rows => rows
      | _ => #[]
    let record (refused : List (Nat × String)) : IO Unit := do
      kept.set {
        accepted := (List.range requests.length).filterMap fun i =>
          if refused.any (·.1 == i + 1) then none else some (i + 1)
        refused := refused.map fun (number, why) => refusal number rows[number - 1]! why }
      if !refused.isEmpty && refused.length == requests.length then
        throw (IO.userError "every operation was refused")
    let program ← IO.FS.withTempDir fun work => do
      match output with
      | none =>
        if keepGoing then throw (IO.userError "--keep-going needs an output directory")
        let ast ← readProgram sourcePath
        let nodes ← IO.ofExcept (ESTreeUnits.nodes ast)
        let some first := requests.head? | throw (IO.userError "expected at least one operation")
        -- Without a deployment, the first operation's module names the input.
        match ← IO.ofExcept (standalone? first.module nodes requests) with
        | some decoded => return (← IO.ofExcept (checked intrinsics decoded requests [] false)).1.1
        | none =>
          let file ← IO.ofExcept (GraphModule.fromAST first.module ast)
          let input ← IO.ofExcept (({} : GraphInput).push file)
          return (← IO.ofExcept (checkedGraph intrinsics first.module input requests)).program
      | some path =>
        let out ← IO.ofExcept (outputDirectory path)
        runSource intrinsics sourcePath out work requests standIns keepGoing record
    let single := match requests with
      | [.move request] => [("source", Json.str request.source), ("target", Json.str request.target)]
      | _ => []
    finish (single ++ [("modules", Lean.toJson (program.modules.map (·.name)))])
  catch e =>
    IO.println (verdict "rejected" (← report [("reason", .str e.toString)])).compress
    pure 1

end EsmSplit.Approaches.Operations

def main (args : List String) : IO UInt32 :=
  EsmSplit.Approaches.Operations.main args
