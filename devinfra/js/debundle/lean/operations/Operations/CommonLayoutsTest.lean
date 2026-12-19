module

import Operations.CommonEntry
import Operations.CorpusBatchFixture
import Operations.ScalarStartup

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def observe {p : Program} (link : CheckedLink p World.probe []) (name : String) :
    Except String (Option Float) := do
  let l := link.forWorld ScalarStartup.world []
  let exports ← EntryExports.resolve p.entry l.linked
  let some a := exports.lookup name | throw "missing export"
  match Machine.runProgram ScalarStartup.world [] 128 p with
  | .throw (.error .reference _) _ => return none
  | .ok () s =>
    let some (.num v) := (s.cellAt a).bind (·.value) | throw "not a number"
    return some v
  | _ => throw "unexpected startup result"

private def exercise (root : System.FilePath) (file config exported : String)
    (order : List Nat) (old : Float) (new : Option Float) : IO Unit := do
  let (state,.batch ms req ord) ← CorpusBatchFixture.load root file config [.ecmascript]
    | throw (IO.userError "expected authored batch")
  for retain in [false,true] do
    let a ← IO.ofExcept ((state.inspectBatch [] ms req ord retain).mapError (·.reason))
    let p := state.installed
    let q := a.candidate
    unless AlignedScalarRows.source a.pair == List.range order.length &&
        AlignedScalarRows.target a.pair == order do
      throw (IO.userError s!"unexpected linked schedule in {file}/{config} retain={retain}")
    let before ← IO.ofExcept (observe a.pair.before exported)
    let after ← IO.ofExcept (observe a.pair.after exported)
    unless before == some old && after == new do
      throw (IO.userError s!"unexpected {exported} in {file}/{config}")
    let bad := some old != new
    match CommonValidator.check a.pair with
    | .ok c =>
      if bad then throw (IO.userError s!"accepted {file}/{config}")
      have _full := (c.exactLayout [.ecmascript]).allOutcomes
      let src ← IO.ofExcept (ScalarStartup.source p [] 128)
      have _normal := ScalarStartup.transfer (c.exactLayout [.ecmascript]) src (c.checkpoint _ _ _)
      for n in [0,1] do
        let .fuel := beforeJobs ScalarStartup.world [] n p | throw (IO.userError "expected low fuel")
        let .fuel := beforeJobs ScalarStartup.world [] n q | throw (IO.userError "changed low fuel")
    | .error why => unless bad && why == "conflicting schedule" do throw (IO.userError why)
    IO.println s!"{file}/{config} retain={retain} {AlignedScalarRows.target a.pair}: {exported} {repr before}/{repr after}"

public def main (args : List String) : IO Unit := do
  let [calls,arith] := args | throw (IO.userError "expected capture and arithmetic roots")
  for (file,v) in [("constant.mjs",0.0),("capture.mjs",3.0),("write.mjs",0.0)] do
    exercise calls file "safe.yaml" "snapshot" [0,1,2,4,3] v (some v)
    exercise calls file "unsafe.yaml" "snapshot" [0,1,4,2,3] v (some (if file == "write.mjs" then 1 else v))
  exercise arith "entry.mjs" "cross.yaml" "before" [2,0,1,3,4,5,6] 10 (some 10)
  exercise arith "entry.mjs" "independent.yaml" "before" [0,1,3,4,5,2,6] 10 (some 10)
  exercise arith "snapshot.mjs" "snapshot.yaml" "before" [1,2,0] 10 (some 10)
  exercise arith "entry.mjs" "early.yaml" "before" [1,0,2,3,4,5,6] 10 none
  exercise arith "entry.mjs" "advance.yaml" "before" [0,1,2,3,5,4,6] 10 (some 15)
