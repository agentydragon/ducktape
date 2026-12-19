module

import Operations.OfferGraph
import Operations.StartupTransfer
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations BatchSelection

private def entry := "entry.mjs"

private def tableMove : MoveOperation := ⟨entry, "table.mjs", [0], .exact []⟩
private def keyMove : MoveOperation := ⟨entry, "key.mjs", [1], .exact []⟩
private def aliasMove : MoveOperation := ⟨entry, "alias.mjs", [2], .exact ["table.mjs"]⟩

private def prepare (capture stop : Bool) : IO GraphState := do
  let rhs := if capture then "Object.defineProperty" else "7"
  let text := "const table = " ++ rhs ++ "; const key = true; const alias = table; export const pair = [key, alias];" ++
    (if stop then "throw 7;" else "")
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let start ← IO.ofExcept (GraphState.init [.ecmascript] entry input)
  let table ← IO.ofExcept ((start.apply (.move tableMove) []).mapError (·.reason))
  IO.ofExcept ((table.apply (.move keyMove) []).mapError (·.reason))

private abbrev world := HostPremises.ecmascript.specialize World.probe
private instance : DecidableEq world.σ := inferInstanceAs (DecidableEq Unit)

private def exercise (capture stop : Bool) : IO Unit := do
  let s ← prepare capture stop
  let b : OfferTree.Batch := {existing := [], moves := [aliasMove], rows := [], order := .checked}
  let run := OfferGraph.run s b
  unless run.path == (if capture then .offered else .full) do throw (IO.userError "wrong retry path")
  let i ← IO.ofExcept (run.result.mapError (·.reason))
  let next := i.step.next
  have _planned := i.fromPlan
  have _settled := i.step.settled
  have _installed := i.step.installed
  have _candidate := i.step.target
  unless i.winner.flag == capture && next.layout.moves == [tableMove, keyMove, aliasMove] do
    throw (IO.userError "wrong winner or move history")
  let requests := (next.checked.program.find entry).map fun m => (m.imports.map (·.source)).eraseDups
  let expected := (if capture then ["table.mjs"] else []) ++ ["key.mjs", "alias.mjs"]
  unless requests == some expected do throw (IO.userError s!"wrong entry requests: {requests}")
  let link ← IO.ofExcept next.layout.link
  let order := (unitsOf link.linked).map (·.id)
  let rows := (if capture then [0,1,2,3] else [1,0,2,3]) ++ (if stop then [4] else [])
  unless order == rows do throw (IO.userError s!"wrong installed row order: {order}")
  let .isTrue ps := decEq next.promises [.ecmascript] | throw (IO.userError "wrong promises")
  have admitted : HostPromise.Worlds next.promises world := by
    rw [ps]
    intro p hp
    obtain rfl := List.mem_singleton.mp hp
    exact HostPremises.ecmascript.satisfied_specialize World.probe
  let d := next.startupDisplay
  let startup := next.checkSavedStartup admitted i.step.exactLevel
  if stop then
    for prog in [next.installed, next.layout.installed] do
      let .throw (.num 7) _ := beforeJobs world d referenceFuel prog | throw (IO.userError "lost throw")
    let .error "machine startup did not complete normally" := startup |
      throw (IO.userError "throwing source received a normal startup receipt")
  else
    let _ ← IO.ofExcept startup
    let .ok () st := beforeJobs world d referenceFuel next.layout.installed |
      throw (IO.userError "target did not finish")
    let names ← IO.ofExcept (EntryExports.resolve entry link.linked)
    let some pair := names.lookup "pair" | throw (IO.userError "lost original export")
    let some (.obj addr) := (st.cellAt pair).bind Binding.value | throw (IO.userError "pair not initialized")
    let some arr := st.objAt addr | throw (IO.userError "missing array")
    let value := if capture then Val.host Object.definePropertyHandle else .num 7
    unless arr.props.lookup (.str "0") == some (.data (.bool true) true true true) &&
        arr.props.lookup (.str "1") == some (.data value true true true) do
      throw (IO.userError "wrong public array")
  IO.println s!"retained={i.winner.flag}, throw={stop}, requests={expected}, rows={order}"

public def main : IO Unit := do
  exercise false false
  exercise true false
  exercise true true
