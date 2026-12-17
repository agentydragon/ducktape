module

import Operations.StartupTransfer
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def checkDelivery {p : Program} {w : World} {d : Display}
    (link : CheckedLink p w d) (answer : Float) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some live := cells.lookup "live" | throw (IO.userError "missing live")
  let some result := cells.lookup "result" | throw (IO.userError "missing result")
  let trace := machineTrace 256 0 (unitsOf link.linked) link.ready
  let .normal _ paused := trace
    | throw (IO.userError "startup stopped")
  let [.reaction _ none (some _) (.num 2)] := paused.jobs.toList
    | throw (IO.userError "missing the pending await")
  let .ok .undef _ := readCell live paused | throw (IO.userError "the job ran too early")
  let .ok (.obj promise) _ := readCell result paused | throw (IO.userError "missing promise")
  let .fuel := Machine.drainJobs 256 0 paused
    | throw (IO.userError "a nonempty queue completed with zero job budget")
  let out := trace.finish 256
  unless OrderedMachine.observed cells live result promise (.num answer) (.num answer) out do
    throw (IO.userError "wrong resumed write or promise settlement")

-- With only one tick an await statement can stop before the inert
-- declaration would return. The same filtered schedule is not enough.
private def tinyBounds : IO Unit := do
  let pause : Nat × Stmt := (0, .expr (.prim (.await .discard) [.var "x"]))
  let idle : Nat × Stmt := (1, .varDecl "x")
  -- A first tick only enters the expression or body. It cannot yet
  -- perform the call, read the absent name or run the finally clause.
  let heads : List Stmt := [.expr (.call (.var "absent") []), .block [.throw (.num 1)],
    .tryFinally (.throw (.num 1)) (.block []), .loop [] (.var "absent") .undef (.block []) false,
    .forOf .var (.object []) .null (.block []), .opaque 0 [] [] [] (.closures [])]
  for head in heads do
    let program := Program.single [head]
    let link ← IO.ofExcept (checkLink program)
    unless OrderedMachine.pureStart (unitsOf link.linked) do
      throw (IO.userError "missed a pure first transition")
    for fuel in [0, 1] do
      let .fuel := Machine.runProgram World.probe [] fuel program
        | throw (IO.userError "statement performed work below two ticks")
  let p : Program := ⟨"entry", [⟨"entry", [], [pause, idle], []⟩]⟩
  let q : Program := ⟨"entry", [⟨"entry", [], [idle, pause], []⟩]⟩
  let checked ← IO.ofExcept ((checkMoveSchedule [] p q).mapError (·.reason))
  let l ← IO.ofExcept (checkLink p)
  let r ← IO.ofExcept (checkLink q)
  let some ⟨ev⟩ := checked.placement.machine
    | throw (IO.userError "lost the offset proof")
  if OrderedMachine.sameStart (unitsOf l.linked) (unitsOf r.linked) then
    throw (IO.userError "claimed every bound after dropping an inert row")
  let .unknown .. := Machine.runProgram World.probe [] 1 p
    | throw (IO.userError "expected the top-level pause to stop")
  let .fuel := Machine.runProgram World.probe [] 1 q
    | throw (IO.userError "inert row did not consume the tick")
  -- The pause itself need not be pure. Moving an inert declaration
  -- behind it leaves the first transition untouched.
  let tail : Nat × Stmt := (2, .expr (.num 1))
  let a : Program := ⟨"entry", [⟨"entry", [], [pause, idle, tail], []⟩]⟩
  let b : Program := ⟨"entry", [⟨"entry", [], [pause, tail, idle], []⟩]⟩
  let ordered ← IO.ofExcept ((checkMoveSchedule [] a b).mapError (·.reason))
  let left ← IO.ofExcept (checkLink a)
  let right ← IO.ofExcept (checkLink b)
  let some ⟨saved⟩ := ordered.placement.machine
    | throw (IO.userError "missing ordered proof after an unchanged pause")
  if h : OrderedMachine.sameStart (unitsOf left.linked) (unitsOf right.linked) = true then
    have every := saved.schedule ⟨left, right⟩ 0 (.inr h)
    have _atOne := every.run World.probe [] (fuel := 1) (by decide)
    for program in [a, b] do
      let .unknown .. := Machine.runProgram World.probe [] 1 program
        | throw (IO.userError "the common pause must stop on the first tick")
  else throw (IO.userError "missed an identical first pause")
  have _exact := ev.ends ⟨l, r⟩ World.probe []
  let .unknown .. := Machine.runProgram World.probe [] 2 q
    | throw (IO.userError "missing the same stop after the inert row")

public def main (args : List String) : IO Unit := do
  tinyBounds
  let file :: flags := args | throw (IO.userError "expected an entry file")
  let parsed ← IO.ofExcept (NativeJs.resolveSource (← IO.FS.readFile file))
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let op := Operation.move ⟨entry.name, "values.mjs", [0, 1, 2, 3], .exact []⟩
  let next ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
  let .ordered saved := next.layout.proof
    | throw (IO.userError "expected an ordered move")
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let checked (p : Program) := (checkLink p).map (·.forWorld world next.startupDisplay)
  let left ← IO.ofExcept (checked next.installed)
  let output := next.layout.installed
  let right ← IO.ofExcept (checked output)
  let alias := fun (u : LinkedUnit) => u.stmt matches .decl .const "alias" (.var "seed")
  let [a] := (OrderedMachine.active left).filter alias | throw (IO.userError "missing source alias")
  let [b] := (OrderedMachine.active right).filter alias | throw (IO.userError "missing moved alias")
  unless a.env != b.env do throw (IO.userError "the alias did not change scope")
  let result := fun (u : LinkedUnit) => u.stmt matches .decl .const "result" (.call ..)
  let [call] := (OrderedMachine.active left).filter result | throw (IO.userError "missing source call")
  let [moved] := (OrderedMachine.active right).filter result | throw (IO.userError "missing split call")
  unless call.env != moved.env do throw (IO.userError "the call did not change scope")
  let some ⟨ev⟩ := saved.machine
    | throw (IO.userError "missing ordered evidence for the changed alias scope")
  if h : OrderedMachine.sameStart (unitsOf left.linked) (unitsOf right.linked) = true then
    have exactRuns := fun n => ev.run left right n (.inr h)
    have _afterDrain := exactRuns 256
    for fuel in [:8] do
      have _small := exactRuns fuel
      let .fuel := Machine.runProgram world next.startupDisplay fuel output
        | throw (IO.userError "short bound completed the asynchronous split")
  else throw (IO.userError "expected exact equivalence for declaration starts")
  let some _ := transferSchedule [.ecmascript] left right 248
    | throw (IO.userError "ordered machine transfer failed")
  checkDelivery left 42
  checkDelivery right 42
  -- Redirect only one capture. Both bindings start at 40. After the
  -- job writes twin, changing the uncalled reader leaves startup intact.
  let retained := flags == ["retained"]
  let (localName, other) := if retained then ("twin", "alias") else ("alias", "twin")
  let wrong := { output with modules := output.modules.map fun m =>
    if m.name != entry.name then m else
      { m with imports := m.imports.map fun i =>
        { i with names := i.names.map fun (src, dst) => (if dst == localName then other else src, dst) } } }
  let redirected ← IO.ofExcept (checked wrong)
  checkDelivery redirected (if retained then 42 else 12)
  if retained then
    let reader := fun (u : LinkedUnit) => u.stmt matches .decl .const "read" (.func _)
    let [u] := (OrderedMachine.active left).filter reader | throw (IO.userError "missing reader")
    let [v] := (OrderedMachine.active right).filter reader | throw (IO.userError "missing split reader")
    let [z] := (OrderedMachine.active redirected).filter reader | throw (IO.userError "missing wrong reader")
    unless u.env != v.env && v.env.vars.lookup "twin" != z.env.vars.lookup "twin" do
      throw (IO.userError "expected a changed scope and a redirected capture")
  if (transferSchedule [.ecmascript] left redirected 248).isSome then
    throw (IO.userError "accepted a changed capture")
