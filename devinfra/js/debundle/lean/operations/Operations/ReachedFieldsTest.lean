module

import Operations.RecordRotation
import Operations.MachinePrivateReset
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
  let [call,first,read] := work.left | throw (IO.userError "missing call and declaration pair")
  let some ⟨loc⟩ := MachinePrivateReset.ownDeclaration? first
    | throw (IO.userError "missing local initializer")
  let .isTrue safe := decEq (MachinePrivateReset.safe (first.id+1) call) true
    | throw (IO.userError "report reaches the private declaration")
  have _normal := MachinePrivateReset.normalSwap safe (loc World.probe 18)
  if (MachinePrivateReset.ownDeclaration? read).isSome then
    throw (IO.userError "treated a dependent read as private")
  if first.stmt matches .decl _ _ (.obj _) then
    let some ⟨mid,addr,_⟩ := ReachedRecord.build? pair.before.ready first
      | throw (IO.userError "missing record after crossed statement")
    let .decl .var name (.get (.var owner) (.str (.text key))) := read.stmt
      | throw (IO.userError "expected a direct property read")
    let some field := ReachedRecord.field? mid addr read.env owner key
      | throw (IO.userError "missing own field")
    let .isTrue own := decEq field.cell.region addr.region
      | throw (IO.userError "record escaped its binding region")
    let .isFalse nz := decEq addr.region 0 | throw (IO.userError "record in root region")
    let .isTrue access := decEq (accessOk mid [] (outsideRegion addr.region)) true
      | throw (IO.userError "record is reachable outside its private region")
    let .isTrue isolated := decEq (MachinePrivateReset.safe addr.region call) true
      | throw (IO.userError "host call can reach the record")
    let some ⟨dest,bound,live⟩ := MachineProjection.destination? mid read.env name .var
      | throw (IO.userError "missing writable destination")
    let .isFalse privateDest := decEq dest.region 0 | throw (IO.userError "destination in root region")
    let .isTrue closed := decEq (accessOk mid [] (outsideRegion dest.region)) true
      | throw (IO.userError "destination is reachable outside its private region")
    let .isTrue safeDest := decEq (MachinePrivateReset.safe dest.region call) true
      | throw (IO.userError "host call can reach the destination")
    have _across (w : World) (d : Display) (t : State w) (n : Nat) (enough : 8 ≤ n+2)
        (ran : CoreJS.inRegion call.id (Machine.execStmt (n+2) call.env call.stmt)
          (linkState w d mid) = .ok .normal t) :=
      RecordRotation.writeAcross privateDest (accessOk_outsideRegion (s := linkState w d mid) closed)
        safeDest bound live (RecordRotation.readKeptField (t := linkState w d mid) field rfl rfl read.id) ran
        (RecordRotation.readAfterStatement field own nz access isolated n ran read.id) enough
    let .fuel := Machine.runUnits 7 [read] mid | throw (IO.userError "read declaration finished early")
    let .ok () done := Machine.runUnits 8 [read] mid | throw (IO.userError "read declaration failed")
    unless done.cellAt dest == some ⟨some field.value,true⟩ do
      throw (IO.userError "read declaration wrote the wrong value")
    let cells := mid.cells.modify dest.region (·.modify dest.index fun b => {b with mutable := false})
    let frozen := {mid with cells}
    if (MachineProjection.destination? frozen read.env name .var).isSome then
      throw (IO.userError "accepted a frozen dependent destination")
    let .throw (.error .type _) _ := Machine.runUnits 8 [read] frozen
      | throw (IO.userError "frozen dependent destination did not throw")
    let capture : LinkedUnit := (call.id, .expr (.var owner), read.env)
    if MachinePrivateReset.safe addr.region capture then
      throw (IO.userError "accepted a statement reading the protected binding")
  return (graph.installed,next.layout.installed)

private def exercise (p : Program) (owner key : String) (v : Val) (count : Nat) : IO Unit := do
  let linked ← IO.ofExcept (checkLink p)
  let some record := (unitsOf linked.linked).find? (fun u => u.stmt matches .decl _ _ (.obj _))
    | throw (IO.userError "missing record")
  let some ⟨mid,addr,⟨built⟩⟩ := ReachedRecord.build? linked.ready record | throw (IO.userError "record refused")
  if record.stmt matches .decl .var .. then
    let some dest := record.env.vars.lookup owner | throw (IO.userError "missing var destination")
    let cells := linked.ready.cells.modify dest.region (·.modify dest.index fun b => {b with mutable := false})
    let frozen := {linked.ready with cells}
    if (ReachedRecord.build? frozen record).isSome then
      throw (IO.userError "property definitions authorized a frozen var write")
    let .throw (.error .type _) failed := Machine.runUnits (count*6+6) [record] frozen
      | throw (IO.userError "frozen destination did not throw at publication")
    let some obj := failed.objAt addr | throw (IO.userError "publication failed before allocation")
    unless obj.props.lookup (.str key) == some (.data v true true true) do
      throw (IO.userError "publication failed before defining the field")
    let some ⟨some .undef, false⟩ := failed.cellAt dest
      | throw (IO.userError "failed publication changed the frozen binding")
  let some field := ReachedRecord.field? mid addr record.env owner key | throw (IO.userError "field refused")
  unless field.value == v do throw (IO.userError "wrong own value")
  let .ok () inherited := createData objectProto (.str "prototypeKey") (.num 11) mid
    | throw (IO.userError "could not install inherited control")
  let get := Expr.get (.var owner) (.str "prototypeKey")
  let .ok (.val (.num observed)) _ := Machine.run 16 (.expr record.env get, []) inherited
    | throw (IO.userError "ordinary lookup missed the inherited key")
  unless observed == 11 && (ReachedRecord.field? inherited addr record.env owner "prototypeKey").isNone do
    throw (IO.userError "read an inherited value as own")
  -- Setup and return cost six ticks; each property adds six more.
  unless ReachedRecord.width record == count do throw (IO.userError "wrong record width")
  have _ := built.machine World.probe []
  let ticks := count*6+6
  let state := linkState World.probe [] linked.ready
  let .fuel := Machine.runUnits (ticks-1) [record] state | throw (IO.userError "machine finished early")
  let .ok () mach := Machine.runUnits ticks [record] state | throw (IO.userError "machine failed at boundary")
  let some actual := ReachedRecord.field? mach addr record.env owner key | throw (IO.userError "lost own field")
  unless actual.value == v do throw (IO.userError "wrong machine value")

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
