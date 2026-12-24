module

import Checker.Host.Allocation
import Checker.Host.Crossing
import Checker.Host.Footprint
import Checker.Machine.Batch
import Checker.Machine.Object
import Checker.RecordRotation
import Checker.Startup.Transfer
import EsmSplit.CoreJS.Equivalence.StateMatch
import NativeJs.Input

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

/-- Use the same module and extraction as stable_member_read_test, including
the stop at report. Require saved machine evidence for both moves. -/
private def moved (source : String) : IO (Program × Program) := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let next ← IO.ofExcept ((graph.apply (.move ⟨"entry.mjs","worker.mjs",[1,2],.exact []⟩) []).mapError (·.reason))
  let .behavioral (.observation ..) := next.layout.proof
    | throw (IO.userError "expected a machine stop observation and saved exchange script")
  let pair ← IO.ofExcept (checkProbePair graph.installed next.layout.installed)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  if (Compose.compare? pair.before.ready work.left work.right).isSome then
    throw (IO.userError "promoted a stop across the opaque call")
  let [call,first,read] := work.left | throw (IO.userError "missing call and declaration pair")
  let some supplied := HostRotation.commute? work [] pair.before.ready [call] first
    | throw (IO.userError "could not move the supplier across report")
  let mid := supplied.next
  let some moved := HostRotation.commute? work [] mid [call] read
    | throw (IO.userError "could not move the dependent read across report")
  let .decl .var x rhs := read.stmt | throw (IO.userError "missing dependent var")
  let owner ← match rhs with
    | .get (.var x) _ | .binary .mul _ (.var x) => pure x
    | _ => throw (IO.userError "unexpected dependent read")
  let some dest := read.env.vars.lookup x | throw (IO.userError "missing dependent binding")
  let .fuel := Machine.runUnits 7 [read] mid | throw (IO.userError "read declaration finished early")
  let .ok () done := Machine.runUnits 8 [read] mid | throw (IO.userError "read declaration failed")
  unless (StateMatch.probe moved.next done).isSome do
    throw (IO.userError "read declaration wrote the wrong value")
  let cells := mid.cells.modify dest.region (·.modify dest.index fun b => {b with mutable := false})
  let frozen := {mid with cells}
  if (HostRotation.commute? work [] frozen [call] read).isSome then
    throw (IO.userError "accepted a frozen dependent destination")
  let .throw (.error .type _) _ := Machine.runUnits 8 [read] frozen
    | throw (IO.userError "frozen dependent destination did not throw")
  let capture : LinkedUnit := (call.id, .expr (.var owner), read.env)
  if (HostRotation.commute? work [] pair.before.ready [capture] first).isSome then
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

private def freshRecord : IO Unit := do
  let source := "var saved = Object.defineProperty; const record = { size: 1 }; export { record, saved };"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let next ← IO.ofExcept ((graph.apply (.move ⟨"entry.mjs","worker.mjs",[1],.exact []⟩) []).mapError (·.reason))
  let .behavioral (.observation ..) := next.layout.proof
    | throw (IO.userError "missing fresh-record observation across the lookup")
  let pair ← IO.ofExcept (checkProbePair graph.installed next.layout.installed)
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let [peer,record] := work.left | throw (IO.userError "missing lookup and record")
  let some _ := HostRotation.commute? work [] pair.before.ready [peer] record
    | throw (IO.userError "lookup could not cross an independent record")
  let exposed : LinkedUnit := (peer.id, .expr (.var "record"), record.env)
  if (HostRotation.commute? work [] pair.before.ready [exposed] record).isSome then
    throw (IO.userError "accepted a lookup of the moved record")

private def keyTest (fields expr : String) (ps : List HostPromise) (v : Val) : IO Unit := do
  let source := "report(0); var props = { " ++ fields ++ " }; var chosen = " ++ expr ++ "; export { chosen };"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init ps "entry.mjs" input)
  let next ← IO.ofExcept ((graph.apply (.move ⟨"entry.mjs","worker.mjs",[1,2],.exact []⟩) []).mapError (·.reason))
  let .behavioral (.observation ..) := next.layout.proof
    | throw (IO.userError s!"missing machine observation for {expr}")
  let pair ← IO.ofExcept (checkProbePair graph.installed next.layout.installed)
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let [call,first,read] := work.left | throw (IO.userError "missing membership rows")
  let some supplied := HostRotation.commute? work ps pair.before.ready [call] first
    | throw (IO.userError s!"missing supplier proof for {expr}")
  let some h := HostRotation.commute? work ps supplied.next [call] read
    | throw (IO.userError s!"missing lookup proof for {expr}")
  let .ok () t := Machine.runUnits h.ticks [read] supplied.next
    | throw (IO.userError "lookup exhausted its proved budget")
  let some dest := read.env.vars.lookup "chosen" | throw (IO.userError "missing key binding")
  unless t.cellAt dest == some ⟨some v,true⟩ do throw (IO.userError "wrong key result")
  if !ps.isEmpty &&
      (HostRotation.commute? work [.objectPrototypeOwnAbsent "other"] supplied.next [call] read).isSome then
    throw (IO.userError "accepted an unrelated prototype promise")

/-- Move the rows past `call` one at a time, each from the state its predecessors leave. -/
private def crossAll {p q : Program} (work : MachineFamily.Prepared p q) (call : LinkedUnit)
    (ready : State World.probe) (rows : List LinkedUnit) : Option (Nat × State World.probe) :=
  rows.foldlM (init := (0, ready)) fun (ticks, s) row => do
    let h ← HostRotation.commute? work [] s [call] row
    return (max ticks h.ticks, h.next)

private def strings : IO Unit := do
  let source := "report('before'); const prefix = 'item'; const key = `[${prefix}]`; const label = key + ':' + prefix; export { label };"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let next ← IO.ofExcept ((graph.apply (.move ⟨"entry.mjs","worker.mjs",[1,2,3],.exact []⟩) []).mapError (·.reason))
  let .behavioral (.observation ..) := next.layout.proof
    | throw (IO.userError "missing machine observation for derived strings")
  let pair ← IO.ofExcept (checkProbePair graph.installed next.layout.installed)
  let [call,first,key,label] := OrderedMachine.active pair.before | throw (IO.userError "unexpected string schedule")
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let some (cost,_) := crossAll work call pair.before.ready [first,key,label]
    | throw (IO.userError "missing constant sequence")
  if (crossAll work call pair.before.ready [key,first,label]).isSome then
    throw (IO.userError "accepted an uninitialized template binding")
  let .ok () t := Machine.runUnits cost [first,key,label] pair.before.ready
    | throw (IO.userError "derived strings exhausted their budget")
  let some c := label.env.vars.lookup "label" | throw (IO.userError "missing string binding")
  unless t.cellAt c == some ⟨some (.str "[item]:item"),false⟩ do throw (IO.userError "wrong derived string")

/-- The closure stored in pick refers to sizes. It is unreachable from
report, even though it lies outside the sizes region. -/
private def series : IO Unit := do
  let source := "report('sizes'); var sizes = { small:1, large:2 }, weights = { thin:100, bold:1e3 }, " ++
    "pick = (key) => sizes[key], scale = 3; var chosen = sizes.large; " ++
    "var theme = {name:'dark', strict:true, parent:null, fallback:undefined, palette:{ink:1}, label:()=>theme.name}; " ++
    "var themeName = theme.name, themeStrict = theme.strict, themeParent = theme.parent, themeFallback = theme.fallback; " ++
    "export { chosen, pick, scale, sizes, theme, themeFallback, themeName, themeParent, themeStrict, weights };"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let move := Operation.move ⟨"entry.mjs","early.mjs",[1,2,3,4,5,6,7,8,9,10],.exact []⟩
  let next ← IO.ofExcept ((graph.apply move []).mapError fun e => s!"{source}: {e.reason}")
  let pair ← IO.ofExcept (checkProbePair graph.installed next.layout.installed)
  let call :: rows := OrderedMachine.active pair.before | throw (IO.userError "missing report")
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  if (crossAll work call pair.before.ready rows).isNone then
    throw (IO.userError "failed to move the whole sequence")
  let .behavioral (.observation ..) := next.layout.proof
    | throw (IO.userError "missing observation for the full rotation")

/-- The executable checks the actual chosen certificate. A legacy
fallback returning the same public level would not pass this test. -/
private def crossing (source : String) (ids : List Nat) (ps : List HostPromise) : IO (Except String Unit) := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init ps "entry.mjs" input)
  let move := Operation.move ⟨"entry.mjs","worker.mjs",ids,.exact []⟩
  return do
    let next ← (graph.apply move []).mapError fun e => s!"{source}: {e.reason}"
    let .behavioral (.observation ..) := next.layout.proof
      | throw s!"expected a saved machine observation for {source}"

private def insertion (source : String) (ids : List Nat) (ps : List HostPromise := []) : IO Unit := do
  IO.ofExcept (← crossing source ids ps)

private def batch (source : String) (ids : List Nat) (expected : Bool)
    (imports : List String := []) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let moves : List MoveOperation := [⟨"entry.mjs","worker.mjs",ids,.declared imports⟩]
  let plan ← IO.ofExcept ((graph.inspectBatch [] moves [("entry.mjs",["worker.mjs"])] .checked).mapError (·.reason))
  let work := MachineFamily.prepare plan.pair (OrderedMachine.scheduleRows plan.pair)
  let cuts := Compose.scanPair [] work.pair.before.ready work.left work.right false
  if (cuts.bind fun c => (HostRotation.batch? work [] c).toOption).isSome != expected then
    throw (IO.userError s!"unexpected machine batch verdict for {source}")

/-- Region 2 has a cell but no heap row. Only the cell or a handoff to
the host can expose the object in region 1. -/
private def peerRoots : IO Unit := do
  let cell : Addr := ⟨2,0⟩
  let object : Addr := ⟨1,0⟩
  let env : Env := ⟨[("value",cell)],.undef,none⟩
  let peer : LinkedUnit := (1,.varDecl "value",env)
  let some roots := HostRotation.PeerRoots.ofList? [peer]
    | throw (IO.userError "missing roots for a variable declaration")
  let base := initialState World.probe 1 []
  let state := {base with
    heap := base.heap.set! 1 #[{proto := none, props := []}]
    cells := base.cells.push #[⟨some .undef,true⟩]}
  let visible := Std.HashSet.ofList [0,cell.region]
  unless (roots.check? state visible).isSome do
    throw (IO.userError "rejected a closed cell beyond the heap bounds")
  let assigned := state.assign cell (.obj object)
  if (roots.resume assigned visible []).check.get.isSome then
    throw (IO.userError "accepted the stale cell envelope after assignment")
  unless (roots.propose assigned).check.get.isSome do
    throw (IO.userError "fresh traversal missed the new cell target")
  let handed := {state with world := {state.world with handed := #[object]}}
  for (source,s) in [("cell",assigned), ("host handoff",handed)] do
    if (roots.check? s visible).isSome then
      throw (IO.userError s!"ignored an object exposed by a {source}")
    unless (roots.check? s (visible.insert object.region)).isSome do
      throw (IO.userError s!"rejected the closed envelope for a {source}")
  let read := Expr.var "value"
  unless (roots.extend? [(0,.expr read,env)]).isSome do
    throw (IO.userError "could not extend roots with a read")
  let pause := Expr.prim (.await (.assign "value")) [read]
  if (roots.extend? [(0,.expr pause,env)]).isSome then
    throw (IO.userError "extended roots through an await that retains its environment")

/-- Grow the delayed word at a fixed checkpoint, then independently
carry the original frame through a regular expression and another allocation. -/
private def allocationFrame : IO Unit := do
  let source := "function read() { return target; } function watch() { return late; } " ++
    "report(read); var a = 1; var pattern = /a/g; var b = 2; var target = 3; " ++
    "report(a); report(watch); var late = 4;"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let pair ← IO.ofExcept (checkProbePair graph.installed graph.installed)
  let [call,a,pattern,b,target,later,watch,late] := OrderedMachine.active pair.before
    | throw (IO.userError "unexpected allocation window")
  let some roots := HostRotation.PeerRoots.ofList? [call]
    | throw (IO.userError "missing direct capture index")
  let ahead := fun {s} (f : HostRotation.AllocationFrame s [call]) row =>
    (HostRotation.completes? s row).bind (·.ahead? [] f)
  let some start := (roots.propose pair.before.ready).frame? | throw (IO.userError "missing frame")
  let some ⟨first,frame⟩ := ahead start a | throw (IO.userError "missing first declaration")
  unless (roots.check? first.next frame.visible).isSome do
    throw (IO.userError "independent initialization broke the frame")
  if (roots.check? first.next (frame.visible.erase (target.id+1))).isSome then
    throw (IO.userError "accepted an envelope missing the hoisted reader's target")
  let some (more,added) := roots.extend? [later] | throw (IO.userError "could not extend the capture index")
  let some (both,new) := more.extend? [watch] | throw (IO.userError "missing the second reader")
  let plan := both.resume first.next frame.visible (new ++ added)
  unless plan.check.get.isSome && plan.visible.contains (late.id+1) && !plan.visible.contains (b.id+1) do
    throw (IO.userError "resuming the traversal lost a capture or exposed an unrelated binding")
  if (both.resume first.next frame.visible new).check.get.isSome then
    throw (IO.userError "accepted a traversal that skipped a delayed call")
  if (both.resume first.next (plan.visible.erase (late.id+1)) []).check.get.isSome then
    throw (IO.userError "trusted an incomplete traversal of the new reader")
  let extended := frame.visible.insert (later.id+1)
  if (more.check? first.next extended).isSome then
    throw (IO.userError "ignored the later call's capture")
  unless (more.check? first.next (extended.insert (a.id+1))).isSome do
    throw (IO.userError "rejected the extended envelope")
  let some ⟨step,saved⟩ := ahead frame pattern
    | throw (IO.userError "regular expression lost the allocation frame")
  let incomplete := roots.resume step.next (saved.visible.erase (target.id+1)) []
  if incomplete.frame?.isSome then
    throw (IO.userError "accepted a frame missing the hoisted reader's target")
  let some ⟨second,next⟩ := ahead saved b
    | throw (IO.userError "could not reuse the regular expression's successor frame")
  let .ok () done := Machine.runUnits second.ticks [b] step.next
    | throw (IO.userError "declaration exhausted its budget")
  unless (StateMatch.probe second.next done).isSome do
    throw (IO.userError "summary differs from machine execution")
  if (ahead next target).isSome then
    throw (IO.userError "saved frame ignored the hoisted reader")

/-- A class with a promised symbol key has no summary, so its own proof carries it
past the calls. A hoisted function may reach the class if no call can reach that function. -/
private def promisedClass : IO Unit := do
  let source := "function idle() { return Free; } function read() { return Held; } " ++
    "report(read); report(0); class Free { *[Symbol.iterator]() { yield 1; } } " ++
    "class Held { *[Symbol.iterator]() { yield 1; } }"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let promises := [HostPromise.intrinsic .unreplacedSymbol]
  let graph ← IO.ofExcept (GraphState.init promises "entry.mjs" input)
  let pair ← IO.ofExcept (checkProbePair graph.installed graph.installed)
  let work := MachineFamily.prepare pair (OrderedMachine.scheduleRows pair)
  let [first,second,free,held] := OrderedMachine.active pair.before
    | throw (IO.userError "unexpected class window")
  let crosses := fun ps row => (HostRotation.commute? work ps pair.before.ready [first,second] row).isSome
  unless crosses promises free do
    throw (IO.userError "refused a class that no call can reach")
  if crosses promises held then
    throw (IO.userError "moved a class ahead of a call that can read it")
  if crosses [] free then
    throw (IO.userError "read Symbol ahead of a call without a promise")

/-- Move a wide literal ahead of a host call. The complete property list must stay in source order. -/
private def wideRecord : IO Unit := do
  let indices := List.range 8192
  let props := String.intercalate ", " (indices.map fun i => s!"field{i}: {i}")
  let parsed ← IO.ofExcept (NativeJs.resolveSource ("report(0); var tree = {" ++ props ++ "};"))
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
  let linked ← IO.ofExcept (checkLink graph.installed)
  let [call,row] := OrderedMachine.active linked | throw (IO.userError "unexpected record schedule")
  let some step := HostRotation.summarized? [] linked.ready [call] row
    | throw (IO.userError "could not move a wide record across an independent call")
  let some budget := MachineObject.check? linked.ready row | throw (IO.userError "missing wide declaration")
  unless budget.threshold == indices.length*6+6 && (StateMatch.probe budget.next step.next).isSome do
    throw (IO.userError "wide declaration disagrees with the summary")
  let .ok (.obj a) _ := readVar row.env "tree" step.next | throw (IO.userError "unpublished record")
  let some obj := step.next.objAt a | throw (IO.userError "missing record")
  unless obj.props.map Prod.fst == indices.map (fun i => PropertyKey.str s!"field{i}") do
    throw (IO.userError "wide record changed property order")

private def memberAcrossArray : IO Unit := do
  let move (rhs : String) : IO (Except String GraphState) := do
    let parsed ← IO.ofExcept (NativeJs.resolveSource
      ("var FONT = { body: 1, code: 2 }; var SIZES = [1, 2, 3]; " ++
        "const DEFAULT = " ++ rhs ++ "; export { DEFAULT, SIZES };"))
    let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
    let input ← IO.ofExcept (({} : GraphInput).push file)
    let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
    pure ((graph.apply (.move ⟨"entry.mjs","worker.mjs",[0,2],.exact []⟩) []).mapError (·.reason))
  let next ← IO.ofExcept (← move "FONT.code")
  let .behavioral (.machine _) := next.layout.proof
    | throw (IO.userError "expected an all-outcomes machine proof for the independent member read")
  if (← move "SIZES.length").isOk then
    throw (IO.userError "moved an array read before the array was initialized")

private def aliasOverwrite : IO Unit := do
  let move (expr : String) : IO (Except String GraphState) := do
    let parsed ← IO.ofExcept (NativeJs.resolveSource
      ("const obj = {x: 1, y: 3}; const alias = obj; alias.x = 2; " ++
        "const snap = " ++ expr ++ "; export {obj, snap};"))
    let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
    let input ← IO.ofExcept (({} : GraphInput).push file)
    let graph ← IO.ofExcept (GraphState.init [] "entry.mjs" input)
    pure ((graph.apply (.move ⟨"entry.mjs","worker.mjs",[0,1,3],.exact []⟩) []).mapError (·.reason))
  for expr in ["obj.y","[0, 1]"] do
    let next ← IO.ofExcept (← move expr)
    let .behavioral (.machine _) := next.layout.proof
      | throw (IO.userError s!"missing all-outcomes proof across aliased write: {expr}")
  if (← move "obj.x").isOk then
    throw (IO.userError "moved an exported read ahead of its aliased write")

/-- Apply the read rule to the first call and the declaration of `out`,
in the state the preceding rows leave. An accepted read must finish with
the derived value at exactly the derived cost. -/
private def dependent (source : String) (ps : List HostPromise) : IO Bool := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init ps "entry.mjs" input)
  let linked ← IO.ofExcept (checkLink graph.installed)
  let (pre,call :: tail) := (OrderedMachine.active linked).span (fun u => !(u.stmt matches .expr _))
    | throw (IO.userError "missing call")
  let some read := tail.find? (fun u => u.stmt matches .decl _ "out" _) | throw (IO.userError "missing read")
  let .ok () s := Machine.runUnits 200 pre linked.ready | throw (IO.userError s!"unexpected prefix: {source}")
  let some h := RecordRotation.dependentWrite? ps s call
      (Thunk.mk fun _ => ⟨HostPromise.intrinsics ps,fun _ hw => HostPromise.intrinsics_worlds hw⟩) read
    | return false
  if (HostPromise.intrinsics ps).isEmpty then
    let .fuel := Machine.runUnits (h.ticks-1) [read] s | throw (IO.userError s!"read finished early: {source}")
    let .ok () t := Machine.runUnits h.ticks [read] s | throw (IO.userError s!"read missed its budget: {source}")
    unless (t.cellAt h.dest).bind Binding.value == some h.value do
      throw (IO.userError s!"wrong derived value: {source}")
  return true

/-- The declaration kind selects the write, never which reads are understood.
Each refusal differs from an accepted read in what the crossed statement
can reach, or in a lookup that has no proof. -/
private def crossedReads : IO Unit := do
  let boxed := "const box = { size: 2, pad: { left: 3 } }; "
  let accessor := "const box = { get size() { return fail(); } }; "
  let absent := [HostPromise.objectPrototypeOwnAbsent "other"]
  for kind in ["const", "let", "var"] do
    let source (setup call rhs : String) := setup ++ call ++ kind ++ " out = " ++ rhs ++ "; export { out };"
    for (setup,rhs,ps) in [
        ("let text = 'item'; ", "`[${text}]:` + text + 1", []),
        ("let width = 2; ", "-width * 3", []),
        (boxed, "'left' in box.pad ? box.size * box.pad.left + 1 : fail()", []),
        (boxed, "box.other ? fail() : 'other' in box.pad", absent),
        (accessor, "'size' in box", []),
        ("const width = 2; ", "Math.PI * width", [HostPromise.ecmascript])] do
      unless ← dependent (source setup "report(0); " rhs) ps do
        throw (IO.userError s!"missed a preserved read: {source setup "report(0); " rhs}")
    for (setup,call,rhs,ps) in [
        -- The call receives the object, an alias, a nested receiver or a writer.
        (boxed, "report(box); ", "box.size", []),
        (boxed ++ "const alias = box; ", "report(alias); ", "'size' in box", []),
        (boxed, "report(box.pad); ", "box.pad.left", []),
        ("let width = 2; ", "report(() => { width = 3; }); ", "-width * 3", []),
        ("let text = 'item'; ", "text = 'changed'; ", "`[${text}]`", []),
        (boxed ++ "function shrink() { delete box.size; } ", "shrink(); ", "'size' in box", []),
        -- It can observe the destination.
        (boxed, "report(() => out); ", "'size' in box", []),
        -- The getter could run code. An inherited or unpromised key has no proof.
        (accessor, "report(0); ", "box.size", []),
        ("const box = { __proto__: { size: 2 } }; ", "report(0); ", "'size' in box", []),
        (boxed, "report(0); ", "'other' in box", []),
        (boxed, "report(0); ", "box.missing", absent),
        ("const width = 2; ", "report(0); ", "Math.PI * width", []),
        -- These reads throw.
        ("const width = 2; ", "report(0); ", "'size' in width", []),
        ("", "report(0); ", "later + 1; const later = 2", [])] do
      if ← dependent (source setup call rhs) ps then
        throw (IO.userError s!"accepted an unsafe read: {source setup call rhs}")
    -- The same rule through a complete move.
    for (setup,rhs,ps) in [
        ("const text = 'item'; ", "`[${text}]:` + text", []),
        (boxed, "'size' in box ? box.pad.left : fail()", []),
        (boxed, "'other' in box", absent),
        ("const width = 2; ", "Math.PI", [HostPromise.ecmascript])] do
      insertion (source setup "report(0); " rhs) [0,2] ps
      let exposed := source setup "report(() => out); " rhs
      if (← crossing exposed [0,2] ps).isOk then throw (IO.userError s!"moved an observed destination: {exposed}")
    let trapped := source "const box = new Proxy({ size: 2 }, {}); " "report(0); " "'size' in box"
    if (← crossing trapped [0,2] [.ecmascript]).isOk then
      throw (IO.userError "answered a membership test through a proxy")

public def main : IO Unit := do
  aliasOverwrite
  crossedReads
  peerRoots
  allocationFrame
  promisedClass
  wideRecord
  let captured := "var shared = 0; report(shared); var first = 2; var second = 3; "
  let after := "var last = 4; console.log(first,second,last);"
  batch (captured ++ "report(shared); " ++ after) [2,3,5] true
  batch (captured ++ "report(last); " ++ after) [2,3,5] false
  let growing := "function read() { return last; } " ++ captured
  batch (growing ++ "report(shared); report(0); " ++ after) [3,4,7] true
  batch (growing ++ "report(read); report(0); " ++ after) [3,4,7] false
  batch "report(0); var first = 2; report(1); var last = 3; console.log(first,last);" [1,3] true
  batch "report(0); var first = 2; report(last); var last = 3; console.log(first,last);" [1,3] false
  let prefixRows := "var first = 2; var second = 3; "
  batch (prefixRows ++ "report(1); console.log(first,second);") [2] true
  batch (prefixRows ++ "report(second); console.log(first,second); export { second };") [2] false ["entry.mjs"]
  let inputs := "report(0); var first = 2; var second = 3; "
  let values := "var rows = [first,second]; console.log(rows);"
  batch (inputs ++ "report(1); " ++ values) [1,2,4] true
  let source := "report(0); var seed = { value: 3 }; "
  for init in ["[seed.value]", "[seed.value + 3]", "[{ count: seed.value + 3 }]"] do
    let read := "var rows = " ++ init ++ "; console.log(rows);"
    batch (source ++ "report(1); " ++ read) [1,3] true
    batch (source ++ "seed.value = 5; " ++ read) [1,3] false
  for init in ["/a/g", "{ modes: { a: !0, b: !1 } }"] do
    let tail := "var item = " ++ init ++ "; console.log(item);"
    batch ("report(1); " ++ tail) [1] true
    batch ("report(item); " ++ tail) [1] false
  let alias := "function read() { return saved; } report(0); var make = () => 1; "
  let publish := "var saved = make; console.log(read() === make);"
  batch (alias ++ "report(1); " ++ publish) [2,4] true
  batch (alias ++ "report(read()); " ++ publish) [2,4] false
  let earlier := "var publicValue = 1; function read() { return tree; } "
  let pattern := "var first = 1; var tree = /a/g; var last = 2; console.log(read(),first,last);"
  batch (earlier ++ "report(publicValue); " ++ pattern) [0,3,4,5] true
  batch (earlier ++ "report(read()); " ++ pattern) [0,3,4,5] false
  let tree := "var tree = [{ values: [1, 2] }]; console.log(read());"
  batch (earlier ++ "report(publicValue); " ++ tree) [0,3] true
  batch (earlier ++ "report(read()); " ++ tree) [0,3] false
  let nested := "var tree = [{ values: [1, 2] }]; console.log(tree[0].values);"
  batch ("report(0); " ++ nested) [1] true
  batch ("report(tree); " ++ nested) [1] false
  let literal := "var tree = { z: 1, label: 'a', flag: !0 }; console.log(tree.z);"
  batch ("report(0); " ++ literal) [1] true
  batch ("report(tree); " ++ literal) [1] false
  let record := "var dict = { next: () => 3, values: [] }; console.log(dict.next());"
  batch ("report(0); " ++ record) [1] true
  batch ("report(dict); " ++ record) [1] false
  let hoist := "function read() { return last; } function indirect() { return read(); } "
  let use := "var last = 3; console.log(indirect());"
  batch (hoist ++ "report(1); " ++ use) [3] true
  batch (hoist ++ "report(indirect()); " ++ use) [3] false
  -- With both declarations requested, first is in the prefix. Otherwise
  -- it is one of the crossed rows. An early call invalidates both moves.
  for ids in [[1,3],[3]] do
    let head := "report(0); var first = () => last(); "
    let tail := "var last = () => 3; console.log(first());"
    batch (head ++ "report(1); " ++ tail) ids true
    batch (head ++ "report(first()); " ++ tail) ids false
  insertion "report(0); var first = 2; report(1); var last = 3; console.log(first,last);" [1,3]
  let reader := "const table = { first: 'one', second: 'two' }; " ++
    "class Reader { static mode() { return 'reader'; } read() { return table.second; } } "
  let rows := "report(1); const rows = [[table.first], [table.second]]; export { rows }; "
  insertion (reader ++ "class Child extends Reader { constructor() { super(); } } " ++
    "report(0); class OtherChild extends Reader {} " ++ rows ++ "export { Child, OtherChild };") [0,6]
  insertion (reader ++ "class FieldReader { value = table.second; } report(0); " ++
    "class Child extends FieldReader {} class OtherChild extends Reader {} " ++ rows ++
    "const values = [new Child().value, new OtherChild().read()]; export { values };") [0,7]
  let factory := "function makeAction(guard, read) { function run() { return guard() ? read() : null; } " ++
    "return { guard, run, readLater: () => read() }; } "
  insertion (factory ++ "const table = { first: 'one', second: 'two' }; " ++
    "const action = makeAction(() => true, () => table.second); report(0); " ++
    "const rows = [[table.first], [table.second]]; const value = action.run(); export { rows, value };") [1,4]
  insertion (factory ++ "const left = { text: 'left' }; const right = { text: 'right' }; " ++
    "const action = makeAction(() => left.text, () => right.text); report(0); " ++
    "const leftRows = [[left.text]]; const rightRows = [[right.text]]; const value = action.run(); " ++
    "export { leftRows, rightRows, value };") [1,2,5,6]
  insertion ("function describe() { return table.large; } const table = { small: 's', large: 'l' }; " ++
    "const seen = new Set([table.small, table.large]); const chosen = [[table.large]]; " ++
    "export { chosen };") [1,3]
  insertion ("const width = 6, height = 7; const area = scale => width * height * scale; " ++
    "record('start'); const label = 'area'; function describe() { return label; } " ++
    "var events; function record(event) { events = (events || '') + event; globalThis.seen = event; } " ++
    "export { describe, area, events };") [4,5]
  insertion ("Object.defineProperty(Object.prototype, 'unrelated', { value: 'allowed' }); " ++
    "hook('before'); var Kind = (e => (e.first = 'one', e.second = 'two', e))(Kind || {}); " ++
    "export { Kind };") [2] [.objectPrototypeOwnAbsent "first", .objectPrototypeOwnAbsent "second", .ecmascript]
  insertion ("hook('before'); var Kind = (e => (e[e.low = 0] = 'low', e[e.high = 4.5] = 'high', e))" ++
    "(Kind || {}); export { Kind };") [1]
    [.objectPrototypeOwnAbsent "low", .objectPrototypeOwnAbsent "0", .objectPrototypeOwnAbsent "high",
      .objectPrototypeOwnAbsent "4.5", .ecmascript]
  insertion ("export const events = []; function hook(...args) { events.push(args); } " ++
    "hook('initialize'); const terms = ['name:', 'path:', 'type:']; " ++
    "const prefixes = ['date:', ...terms]; export { prefixes };") [3,4] [.nativeArrayIteration]
  insertion ("hook('initialize'); const terms = ['name:', 'path:', 'type:']; " ++
    "const prefixes = ['date:', ...terms]; export { prefixes };") [1,2] [.nativeArrayIteration]
  insertion ("const table = { first: '__proto__', second: 'two' }; " ++
    "const index = { [table.first]: 'first', [table.second]: 'second' }; report(0); " ++
    "const rows = [[table.first],[table.second]]; export { index, rows };") [0,3]
  insertion ("const table = { first: 'one', second: 'two' }; " ++
    "class Reader { read() { return table.second; } } report(0); " ++
    "const rows = [[table.first],[table.second]]; export { Reader, rows };") [0,3]
  insertion ("const read = () => value; const keys = new WeakSet([]); " ++
    "const sample = () => value; const value = 7; export { read, sample };") [2,3] [.ecmascript]
  insertion ("console.log('before'); var observer = n => helper(n); var alias = observer; " ++
    "console.log('between'); var helper = n => n * 2; export { alias, helper };") [4]
  insertion ("report(0); const table = [{ id: 'first', items: ['a', 'b'] }]; " ++
    "const describe = row => row.id + ':' + row.items.length; " ++
    "class Point { constructor(x) { this.x = x; } double() { return new Point(this.x * 2); } } " ++
    "export { table, describe, Point };") [1,2,3]
  memberAcrossArray
  insertion ("console.log('before'); var observer = n => helper(n); var unrelated = () => 3; " ++
    "console.log('between'); var helper = n => n * 2; export { observer, unrelated, helper };") [4]
  insertion ("class Reader { make() { return new Item(); } } " ++
    "!(function () { globalThis.seen = 'prologue'; })(); class Item { value = 17; } " ++
    "export { Reader, Item };") [0,2]
  insertion ("const reader = n => helper(n); !(function () { globalThis.seen = 'prologue'; })(); " ++
    "const helper = n => n + 7; export { reader, helper };") [0,2]
  insertion ("const names = ['alpha', 'beta']; const prefix = 'item'; class Catalog { " ++
    "static [prefix + 'Count'] = names.length; *[Symbol.iterator]() { yield names; } } " ++
    "const empty = {}; export { Catalog, empty, names };") [0,3]
  insertion ("report(0); const left = { label: 'start' }; const right = { label: 'end' }; " ++
    "const unused = 0; const chosen = [[left.label, right.label]]; export { chosen };") [1,2,4]
  insertion ("var small = 's'; const large = 'l'; report('sizes'); " ++
    "var sizes = { [small]: 100, [large]: 1e3, [2 * 3]: 'six', [null]: true }; export { sizes };") [0,1,3]
  insertion ("report('props'); var font = { virgil: 1, excalifont: 5 }, rough = { artist: 1 }, " ++
    "fallback = (key) => font[key]; " ++
    "var defaults = { fontFamily: font.excalifont, roughness: rough.artist, size: 20 }; " ++
    "var families = [font.virgil, font.excalifont]; export { defaults, fallback, families, font };") [1,2,3,4,5]
  insertion ("report(0); var sizes = { small: 1, large: 2 }; " ++
    "var chosen = { pick: sizes.large, label: 'large' }; export { chosen };") [1,2]
  insertion ("report(0); const sizes = { small: 1, large: 2 }; " ++
    "const chosen = { pick: sizes.small, pick: sizes.large }; export { chosen };") [1,2]
  insertion ("report(0); const catalog = { active: { label: 'ready' } }; " ++
    "const labels = [catalog.active.label]; export { labels };") [1,2]
  insertion ("report(0); var sizes = { small: 1, large: 2 }; " ++
    "var chosen = [sizes.small, sizes.large]; export { chosen };") [1,2]
  insertion ("console.log('before'); class Catalog { static create() { return new Catalog(); } " ++
    "*[Symbol.iterator]() { yield 'png'; yield 'avif'; } } " ++
    "console.log([...Catalog.create()].join(','), Catalog.prototype[Symbol.iterator].name); " ++
    "export { Catalog };") [1] [.ecmascript]
  insertion ("const table = { first: 'one', second: 'two' }; report(0); " ++
    "const rows = [table.first, table.second]; export { rows };") [0,2]
  insertion ("const table = { first: 'one', second: 'two' }; report(0); " ++
    "const rows = [[table.first], [table.second]]; export { rows };") [0,2]
  insertion ("report(0); var sizes = { small: 1, large: 2 }; " ++
    "var chosen = [[sizes.small, [], [sizes.large]], [sizes.small]]; export { chosen };") [1,2]
  insertion "const marker = ':'; class Missing extends Error {} console.log(marker, Missing);" [1]
  insertion ("const first = 'a'; const second = 'b'; " ++
    "var Kind = (e => (e.enumMember = 'label', e))(Kind || {}); console.log(first, second, Kind);") [2]
  insertion ("!(function () { globalThis.seen = 'prologue'; })(); " ++
    "const table = [{ id: 'first', items: ['a','b'] }, { id: 'second', items: ['c'] }]; " ++
    "export { table };") [1]
  for kind in ["const", "var"] do
    insertion ("const table = [{ id: 'first', items: ['a','b'] }, { id: 'second', items: ['c'] }]; " ++
      "!(function () { globalThis.seen = 'prologue'; })(); " ++
      kind ++ " describe = (row) => row.id + ':' + row.items.length; export { describe, table };") [0,2]
  insertion ("console.log('before'); const label = ({ __proto__: null }.enumMember = 'label'); " ++
    "export { label };") [1]
  for arg in ["{ __proto__: null }","Kind || { __proto__: null }"] do
    insertion ("console.log('before'); var Kind = (e => (e.enumMember = 'label', e))(" ++
      arg ++ "); console.log(Object.hasOwn(Kind, 'enumMember')); export { Kind };") [1]
  let angles := "!(function () { console.log('prologue'); })(); " ++
    "const ANGLE = Math.PI / 12; const E = Math.E / 2; var HALF = Math.PI / 2; export { ANGLE, E, HALF };"
  insertion angles [1] [.ecmascript]
  insertion angles [3] [.ecmascript]
  let symbols := "const state = {}; state.ready = true; " ++
    "var first = Symbol('brand'); const second = Symbol('brand'); export { first, second };"
  insertion symbols [2,3] [.ecmascript]
  insertion symbols [3] [.ecmascript]
  insertion ("!(function () { console.log('prologue'); })(); var tag = Symbol.for('brand'); " ++
    "const key = Symbol.for('brand'); export { tag, key };") [2] [.ecmascript]
  insertion ("console.log('before'); const options = Object.freeze({ enabled: true, mode: 'basic' }); " ++
    "export { options };") [1] [.intrinsic .objectFreeze]
  let collections := "!(function () { console.log('prologue'); })(); " ++
    "var WM = new WeakMap(); var M = new Map(); var S = new Set(); var WS = new WeakSet(); " ++
    "export { WM, M, S, WS };"
  for id in [1,2,3,4] do
    insertion collections [id] [.ecmascript]
  insertion ("!(function () { console.log('prologue'); })(); " ++
    "var record = { pointers: new Map(), center: null, distance: null }; export { record };") [1] [.ecmascript]
  for ps in [[HostPromise.ecmascript],[HostPromise.intrinsic .mathMin]] do
    insertion "!(function () { console.log('prologue'); })(); var MIN = Math.min; export { MIN };" [1] ps
  insertion "hook('x'); const tag = 'y'; export { tag };" [1]
  insertion ("const events = {}; function record(value) { events.firstEvent = value; } " ++
    "record('x'); const tag = 'y'; export { events, tag };") [3]
  for kind in ["const", "var"] do
    insertion ("!(function () { globalThis.seen = 'prologue'; })(); " ++
      kind ++ " first = () => second(); " ++ kind ++ " second = () => 'v'; console.log(first());") [1,2]
    insertion ("!(function () { globalThis.seen = 'prologue'; })(); " ++
      kind ++ " first = () => second(); " ++ kind ++ " middle = [1]; " ++
      kind ++ " second = () => 'v'; console.log(first(), middle);") [1,3]
  for form in ["class X", "const X = class", "let X = class Inner", "var X = class"] do
    insertion ("const log = []; function note(v) { log.push(v); return v; } " ++
      "class Base { m() { return 'base'; } static s() { return 's'; } } " ++
      "function pick() { note('heritage'); return Base; } log.push('effect'); " ++
      form ++ " { m() { return note('m'); } }; export { X };") [0,1,2,3,5]
  series
  strings
  let absent := [HostPromise.objectPrototypeOwnAbsent "key"]
  keyTest "size: 24" "props.key" absent .undef
  keyTest "size: 24" "'key' in props" absent (.bool false)
  keyTest "size: 24" "'key' in props ? fail() : 7" absent (.num 7)
  keyTest "key: undefined" "'key' in props ? 7 : fail()" [] (.num 7)
  freshRecord
  let (_,q) ← moved "report(0); var sizes = { small: 1, large: 2 }; var chosen = sizes.large; export { chosen };"
  let _ ← moved ("report(0); var sizes = { small: { inner: 1 }, large: 'wide', pick: () => sizes.small }; " ++
    "var chosen = sizes.large; export { chosen };")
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
  let some reached := MachineProjection.intrinsic? [] mid product.env rhs | throw (IO.userError "live number refused")
  unless reached.value == .num 4 do throw (IO.userError "wrong arithmetic result")
  -- Before its initializer the var is undefined, so the read gives NaN.
  let some early := MachineProjection.intrinsic? [] linked.ready product.env rhs | throw (IO.userError "missing early read")
  if early.value == .num 4 ||
      (RecordRotation.dependentWrite? [] linked.ready supplier (Thunk.mk fun _ => .none) product).isSome then
    throw (IO.userError "accepted multiplication before var's numeric initialization")
