module

import Operations.Schedule
import Operations.PrivateThrow
import Operations.PreviewReceipt
import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence
import EsmSplit.CoreJS.VisibleFrameCheck

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending EsmSplit.Approaches.Operations

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

private def program (advanced : Bool) (v : Expr) (exports : List (Name × Name) := []) : Program :=
  let stop := (0, Stmt.throw v)
  let init := (1, Stmt.decl .const "hidden" (.bool true))
  ⟨"entry", [⟨"entry", [], if advanced then [init, stop] else [stop, init], exports⟩]⟩

/-- Even the weakest machine comparison preserves a user throw. Changing
fuel cannot turn a completed reference error into the Boolean throw. -/
private theorem different {p q : Program} {i j : Nat} {s t : State World.probe} {msg : String}
    (source : Machine.runProgram World.probe [] i p = .throw (.error .reference msg) s)
    (target : Machine.runProgram World.probe [] j q = .throw (.bool true) t) :
    ¬ Equivalent .endings (HostPromise.Worlds []) p q := by
  intro eq
  have left : Machine.Suspending.Ends World.probe [] p (.throw (.error .reference msg) s) :=
    ⟨i, source, by simp⟩
  have right : Reaches World.probe [] q (.user (.bool true)) (snapshot t (.bool true)) :=
    reaches_iff_run.mpr ⟨j, by rw [target]; exact ⟨rfl, rfl⟩⟩
  have admit : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
  have impossible := (reaches_iff left).mp ((eq.2 (.bool true) _ admit [] _).mpr right)
  cases impossible.1

/-- A common primitive throw exposes the same snapshot across both
executions. Making the changed binding a public root breaks the frame. -/
private def primitive (arg : Expr) (expected : Val) (alias : Bool := false) : IO Unit := do
  let exports := if alias then [("live","hidden")] else []
  let p := program false arg exports
  let q := program true arg exports
  let pair ← IO.ofExcept (checkProbePair p q)
  let checked ← IO.ofExcept (checkLinkedMove [] pair true)
  let .exchanged _ result (some refusal) (.script _ steps) := checked |
    throw (IO.userError "expected the private throw's bounded script and first failure")
  let .observation _ := result.result.evidence | throw (IO.userError "missing saved throw observation")
  let steps := steps.materialize
  unless result.strength == .upToStop && steps == some [0] do
    throw (IO.userError "changed primitive-throw publication")
  let layout : CheckedSchedule [] p q := ⟨pair, checked.proof⟩
  let some proof := layout.preview? | throw (IO.userError "missing machine preview for primitive throw")
  if proof.family?.isSome then throw (IO.userError "throw preview supplied deployment checkpoints")
  let .isTrue level := decEq layout.proof.strength .upToStop | throw (IO.userError "wrong preview level")
  have _preview : Equivalent .upToStop (HostPromise.Worlds []) p q := by
    rw [← level]
    exact proof.agreement
  let some ⟨cert⟩ := PrivateThrow.entry? pair steps | throw (IO.userError "missing private throw certificate")
  have _observations : Equivalent .upToStop (HostPromise.Worlds []) p q := cert.equivalent []
  if (PrivateThrow.entry? pair none).isSome || (PrivateThrow.entry? pair (some [1])).isSome then
    throw (IO.userError "accepted an absent or stale swap script")
  let some inventory := refusal.get.exchangeInventory.get | throw (IO.userError "lost exchange diagnostics")
  unless inventory.checked == 1 && inventory.refusals == #[(0,1)] do
    throw (IO.userError "changed refused exchange identities")
  let [(_, env)] := pair.before.linked | throw (IO.userError "missing private scope")
  let some c := env.vars.lookup "hidden" | throw (IO.userError "missing private cell")
  if alias then
    for linked in [pair.before.linked, pair.after.linked] do
      let cells ← IO.ofExcept (EntryExports.resolve "entry" linked)
      unless cells.lookup "live" == some c do throw (IO.userError "lost live export identity")
  let allowed : HeapNode → Bool := fun
    | .obj a => a.region == globalObject.region
    | .cell _ => false
  match leftEq : Machine.runProgram World.probe [] 4 p, rightEq : Machine.runProgram World.probe [] 4 q with
  | .throw v s, .throw u t =>
    unless v == expected && s.cellAt c == some ⟨none, false⟩ &&
        t.cellAt c == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "expected equal throw values and distinct private bindings")
    let ⟨frame⟩ ← IO.ofExcept (VisibleFrame.check allowed [] [v] s t)
    have same : snapshot s v = snapshot t v := frame.toVisibleFrame.snapshot_eq (frame.values v (by simp))
    have source : Machine.Suspending.Ends World.probe [] p (.throw v s) := ⟨4, leftEq, by simp⟩
    have target : Machine.Suspending.Ends World.probe [] q (.throw u t) := ⟨4, rightEq, by simp⟩
    if eq : u = v then
      have _observed (exit : Exit) (obs : Snapshot World.probe) :
          Reaches World.probe [] p exit obs ↔ Reaches World.probe [] q exit obs := by
        rw [reaches_iff source, reaches_iff target, eq]
        simp only [Observes, same]
      pure ()
    else throw (IO.userError "changed the thrown value")
    let publicCell : HeapNode → Bool := fun n => n == .cell c || allowed n
    let .error "different visible cells" := VisibleFrame.check publicCell [c] [v] s t
      | throw (IO.userError "exposing the changed binding did not distinguish the executions")
  | _, _ => throw (IO.userError "missing primitive throw")

/-- Run both orders from an entry with an actual queued job. A safe job
survives the synchronous throw; a queued closure capturing the write does not frame. -/
private def queued : IO Unit := do
  let hidden : Addr := ⟨2,0⟩
  let env : Env := {vars := [("hidden", hidden)], this := .undef}
  let closure : Obj :=
    {proto := none, props := [],
     code := some (.closure (.mk (.fixed "") .normal false [] [.throw (.var "hidden")]) env [])}
  let s := initialState World.probe 2 []
  let start := {s with cells := #[#[], #[], #[⟨none,false⟩]], heap := s.heap.set! 2 #[closure]}
  let stop : LinkedUnit := (0, .throw (.num 17), env)
  let init : LinkedUnit := (1, .decl .const "hidden" (.bool true), env)
  let reported := {start with microtaskErrors := #[.obj hidden]}
  if (PrivateThrow.rows? reported [stop, init] [init, stop]).isSome then
    throw (IO.userError "a reported callback error exposed the private closure")
  for (callback, safe) in [(globalObject, true), (hidden, false)] do
    let jobs := #[Job.microtask (.obj callback)]
    let start := {start with jobs}
    match PrivateThrow.rows? start [stop, init] [init, stop] with
    | some ⟨rows⟩ =>
      have _reached := rows.machineFrom 0
      unless safe do throw (IO.userError "certified a queued observer of the changed cell")
    | none => if safe then throw (IO.userError "refused unrelated queued work")
    match Machine.runUnits 4 [stop, init] start, Machine.runUnits 4 [init, stop] start with
    | .throw v left, .throw u right =>
      unless v == .num 17 && u == v && left.jobs == jobs && right.jobs == jobs &&
          left.cellAt hidden != right.cellAt hidden do
        throw (IO.userError "expected a synchronous throw with its queued job and private difference")
      let allowed := fun (n : HeapNode) => n.addr.region == globalObject.region
      unless (VisibleFrame.check allowed [] [v] left right).isOk == safe do
        throw (IO.userError "incorrect frame for reached queued roots")
      if !safe && (VisibleFrame.check (fun n => n != .cell hidden) [] [v] left right).isOk then
        throw (IO.userError "ignored the queued closure's edge to the changed cell")
    | _, _ => throw (IO.userError "did not reach the two queue-bearing exits")

/-- A one-element array initializer costs more than the throw. This real
projected result cannot transfer even user throws at every identical bound.
It does not refute comparison at separately sufficient bounds. -/
private def arrayBoundary : IO Unit := do
  let stop := (1, Stmt.throw (.bool true))
  let init := (2, Stmt.decl .const "hidden" (.arr [.null]))
  let mk := fun rows => Program.mk "entry" [⟨"entry", [], rows, []⟩]
  let p := mk [stop, init]
  let q := mk [init, stop]
  let pair ← IO.ofExcept (checkProbePair p q)
  let checked ← IO.ofExcept (checkLinkedMove [] pair true)
  let .exchanged _ choice _ (.script _ steps) := checked |
    throw (IO.userError "expected projected array pivot without a family")
  unless choice.strength == .upToStop do throw (IO.userError "changed array pivot strength")
  let script := steps.materialize
  unless script == some [0] do throw (IO.userError "expected a single array exchange")
  let .observation _ := choice.result.evidence | throw (IO.userError "missing array observation")
  let some proof := (CheckedSchedule.mk pair checked.proof).preview? |
    throw (IO.userError "missing sufficient-budget comparison")
  if proof.family?.isSome then throw (IO.userError "unequal budgets supplied deployment checkpoints")
  match src : Machine.runProgram World.probe [] 4 p, dst : Machine.runProgram World.probe [] 4 q with
  | .throw (.bool true) s, .fuel =>
    have _different : ¬ EndingsAt (Machine.runProgram World.probe [] 4 p) (Machine.runProgram World.probe [] 4 q) := by
      rw [src, dst]
      intro h
      exact (h.user (.bool true) (snapshot s (.bool true))).mp ⟨rfl, rfl⟩
    pure ()
  | _, _ => throw (IO.userError "expected a throw and exhaustion at four")
  for prog in [p, q] do
    let .throw (.bool true) _ := Machine.runProgram World.probe [] 128 prog |
      throw (IO.userError "expected both sufficient-budget throws")

public def main : IO Unit := do
  primitive (.str "interrupted") (.str "interrupted")
  primitive (.num 17) (.num 17) (alias := true)
  queued
  arrayBoundary
  let p := program false (.var "hidden")
  let q := program true (.var "hidden")
  let pair ← IO.ofExcept (checkProbePair p q)
  let [(_, env)] := pair.before.linked | throw (IO.userError "missing private scope")
  let some c := env.vars.lookup "hidden" | throw (IO.userError "missing private binding")
  if (PrivateThrow.entry? pair (some [0])).isSome then
    throw (IO.userError "accepted a throw rooted in the moved declaration")
  if (checkLinkedMove [] pair true).isOk then
    throw (IO.userError "accepted a throw that reads the moved declaration")
  for n in [:4] do
    for prog in [p, q] do
      let .fuel := Machine.runProgram World.probe [] n prog
        | throw (IO.userError "premature private throw")
  match src : Machine.runProgram World.probe [] 4 p, dst : Machine.runProgram World.probe [] 4 q with
  | .throw (.error .reference msg) s, .throw (.bool true) t =>
    have _refused := different src dst
    unless msg == "cannot access 'hidden' before initialization" &&
        s.cellAt c == some ⟨none, false⟩ && t.cellAt c == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "wrong TDZ diagnostic or binding")
  | _, _ => throw (IO.userError "expected a reference error and a Boolean throw")
