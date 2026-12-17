module

import Operations.RecordRotationAudit
import Operations.StartupTransfer
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Use the same module and extraction as stable_member_read_test, including
the stop at report. The reached declaration proof has a narrower scope. -/
private def moved (source : String) : IO (Program × Program) := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let next ← IO.ofExcept ((graph.apply (.move ⟨"entry.mjs","worker.mjs",[1,2],.exact []⟩) []).mapError (·.reason))
  let .behavioral .upToStop _ (.script ..) := next.layout.proof
    | throw (IO.userError "host-call extraction changed its stop guarantee")
  let pair ← IO.ofExcept (checkProbePair graph.installed next.layout.installed)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  if (RecordRotation.compare? [] pair.before.ready work.left work.right).isSome then
    throw (IO.userError "promoted a stop across the opaque call")
  return (graph.installed,next.layout.installed)

private def exercise (p : Program) (owner key : String) (v : Val) (count : Nat) : IO Unit := do
  let linked ← IO.ofExcept (checkLink p)
  let some record := (unitsOf linked.linked).find? (fun u => u.stmt matches .decl _ _ (.obj _))
    | throw (IO.userError "missing record")
  let some ⟨mid,addr,⟨built⟩⟩ := ReachedRecord.build? linked.ready record | throw (IO.userError "record refused")
  let some field := ReachedRecord.field? mid addr record.env owner key | throw (IO.userError "field refused")
  unless field.value == v do throw (IO.userError "wrong own value")
  let .ok () inherited := createData objectProto (.str "prototypeKey") (.num 11) mid
    | throw (IO.userError "could not install inherited control")
  let get := Expr.get (.var owner) (.str "prototypeKey")
  let .ok (.val (.num observed)) _ := Machine.run 16 (.expr record.env get, []) inherited
    | throw (IO.userError "ordinary lookup missed the inherited key")
  unless observed == 11 && (ReachedRecord.field? inherited addr record.env owner "prototypeKey").isNone do
    throw (IO.userError "read an inherited value as own")
  let ticks := count*6+6
  let depth := count+3
  let state := linkState World.probe [] linked.ready
  have _ := built.machine World.probe [] ticks
  have _ := built.eval World.probe [] depth
  let .fuel := Machine.runUnits (ticks-1) [record] state | throw (IO.userError "machine finished early")
  let .fuel := runUnits (depth-1) [record] state | throw (IO.userError "evaluator finished early")
  let .ok () mach := Machine.runUnits ticks [record] state | throw (IO.userError "machine failed at boundary")
  let .ok () evaluated := runUnits depth [record] state | throw (IO.userError "evaluator failed at boundary")
  for finish in [mach,evaluated] do
    let some actual := ReachedRecord.field? finish addr record.env owner key | throw (IO.userError "lost own field")
    unless actual.value == v do throw (IO.userError "wrong interpreter value")

public def main : IO Unit := do
  let (_,q) ← moved "report(0); var sizes = { small: 1, large: 2 }; var chosen = sizes.large; export { chosen };"
  exercise q "sizes" "large" (.num 2) 2
  exercise q "sizes" "small" (.num 1) 2
  let duplicate := Program.single [.decl .const "r" (.obj [.init (.str "key") (.num 1),
    .init (.str "peer") .null, .init (.str "key") (.str "last")])]
  exercise duplicate "r" "key" (.str "last") 3
  exercise duplicate "r" "peer" .null 3
  -- Same extract and stop, but the moved value now reads a numeric supplier.
  let (_,scaled) ← moved "report(0); var spacing = 2; var threshold = 2 * spacing; export { threshold };"
  let linked ← IO.ofExcept (checkLink scaled)
  let [supplier,product,_] := OrderedMachine.active linked | throw (IO.userError "unexpected arithmetic schedule")
  let .ok () mid := Machine.runUnits 12 [supplier] linked.ready | throw (IO.userError "supplier failed")
  let .decl .var _ rhs := product.stmt | throw (IO.userError "missing multiplication")
  let some ⟨val,_,_⟩ := RecordRotation.value? [] mid none product.env rhs | throw (IO.userError "live number refused")
  unless val == .num 4 do throw (IO.userError "wrong arithmetic result")
  if (RecordRotation.value? [] linked.ready none product.env rhs).isSome then
    throw (IO.userError "accepted multiplication before var's numeric initialization")
