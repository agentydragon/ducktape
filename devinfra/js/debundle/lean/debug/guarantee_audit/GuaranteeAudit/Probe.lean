import EsmSplit.Approaches.Operations.Graph
import EsmSplit.CoreJS.Run
import EsmSplit.ModuleFiles

/-! Run the program the operations CLI checks in concrete worlds and report how
it ends. `probe FILE...` lowers every module (as `--lower-all`);
`probe --lowered A,B FILE...` lowers the entry and `A`, `B` and makes every
other module an opaque stand-in, as the CLI's default does for modules no
operation names.

- `probe`: `World.probe`, the linker-check world. Opaque code ends `unknown`.
- `quiet`: opaque code returns `undefined` at once; host functions return
  `undefined`; host references are unanswered.
- `answering`: as `quiet`, but every host reference reads as an opaque
  identity named after it.

Each is one of the worlds every guarantee quantifies over. An `unknown`
whose reason is not an unanswered world request is reached in every world
that drives the run to that point. -/

open Lean (Json)
open EsmSplit.ModuleFiles
open EsmSplit.Approaches.Operations
open CoreJS

namespace GuaranteeAudit

def quiet : World where
  σ := Unit
  init := ()
  step := fun _ _ _ st => (.ret .undef, st)
  talk := fun _ st => (.done (.prim .undef), st)

def answering : World where
  σ := Unit
  init := ()
  step := fun _ _ _ st => (.ret .undef, st)
  hostRef := fun
    | .binding n, st => some (.identity n, st)
    | .property r k, st => some (.identity s!"{r}.{k}", st)
    | .importMeta _, st => some (.undef, st)
  talk := fun _ st => (.done (.prim .undef), st)

/-- Read the entry and its static dependencies. `lowered`: the modules besides
the entry to lower, the rest are stand-ins; `none` lowers every module. -/
def discoverAll (root work : System.FilePath) (entry : GraphModule) (lowered : Option (List String)) :
    IO GraphInput := do
  let mut result : GraphInput := {}
  let mut seen : Std.HashSet String := ({} : Std.HashSet String).insert entry.name
  let mut layer := #[entry]
  let mut pending ← IO.ofExcept entry.dependencies
  repeat
    for file in layer do
      result ← IO.ofExcept (result.push file)
    let mut names := #[]
    for name in pending do
      unless seen.contains name do
        seen := seen.insert name
        names := names.push name
    if names.isEmpty then break
    let standIns := names.filter fun n => lowered.any (!·.contains n)
    let parsedNames := names.filter fun n => !standIns.contains n
    layer := #[]
    pending := []
    if !standIns.isEmpty then
      let summaries ← (← startSummarizeModules root work standIns).finishSummaries
      for name in standIns do
        let some summary := summaries[name]? | throw (IO.userError s!"missing summarized module {name}")
        let summary ← IO.ofExcept (summary.mapError fun why => s!"{name}: {why}")
        let (next, dependencies) ← IO.ofExcept (result.pushStandIn name summary)
        result := next
        pending := dependencies ++ pending
    if parsedNames.isEmpty then continue
    let files ← (← startReadModules root work parsedNames []).finish
    for name in parsedNames do
      let some parsed := files.get? name | throw (IO.userError s!"missing parsed module {name}")
      let file ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports)
      pending := (← IO.ofExcept (file.dependencies.mapError fun why => s!"{name}: {why}")) ++ pending
      layer := layer.push file
  return result

/-- The module and local ordinal of a global unit id. -/
def locate (state : GraphState) (id : Nat) : String :=
  match state.parts.toList.find? fun p => p.base ≤ id && id < p.base + p.file.nodes.size with
  | some p => s!"{p.file.name}#{id - p.base}"
  | none => s!"unit {id} (no source module)"

def describe {W : World} (state : GraphState) (r : Res W Unit) : Json :=
  let common (s : State W) : List (String × Json) :=
    [("logLines", Lean.toJson s.out.size),
      ("lastLog", Lean.toJson (s.out.back?.getD "")),
      ("handed", Lean.toJson s.world.handed.size),
      ("region", Lean.toJson s.region),
      ("at", .str (if s.region == 0 then "between units" else locate state (s.region - 1)))]
  match r with
  | .ok () s => Json.mkObj ([("end", .str "normal")] ++ common s)
  | .throw v s => Json.mkObj ([("end", .str "throw"), ("value", .str (showVal v))] ++ common s)
  | .unknown why s => Json.mkObj ([("end", .str "unknown"), ("why", .str why)] ++ common s)
  | .fuel => Json.mkObj [("end", .str "fuel")]
  | .violated promise => Json.mkObj [("end", .str "violated"), ("promise", .str promise)]

def run (path : System.FilePath) (fuel : Nat) (lowered : Option (List String)) : IO Json := IO.FS.withTempDir fun work => do
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let parsed ← loadModule path work true
  let entry ← IO.ofExcept (GraphModule.fromAST name parsed.program parsed.writtenImports)
  let input ← discoverAll (path.parent.getD ".") work entry lowered
  let state ← IO.ofExcept (GraphState.init [] name input)
  let program := state.installed
  return Json.mkObj [
    ("input", .str path.toString),
    ("modules", Lean.toJson (state.parts.toList.map fun p => (p.file.name, p.base, p.file.nodes.size, p.standIn))),
    ("evalOrder", Lean.toJson program.evalOrder),
    ("probe", describe state (runProgram World.probe [] fuel program)),
    ("quiet", describe state (runProgram quiet [] fuel program)),
    ("answering", describe state (runProgram answering [] fuel program))]

def main (args : List String) : IO UInt32 := do
  let (lowered, paths) := match args with
    | "--lowered" :: names :: rest => (some ((names.splitOn ",").filter (· != "")), rest)
    | _ => (none, args)
  for path in paths do
    IO.println (← run path 100000 lowered).compress
  return 0

end GuaranteeAudit

def main (args : List String) : IO UInt32 :=
  GuaranteeAudit.main args
