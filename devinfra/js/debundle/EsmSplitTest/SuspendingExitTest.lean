module

import EsmSplit.CoreJS.Observation.JobObservation
import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine.Suspending
open CoreJS.LinkedBehavior.JobObservation (Exit Retained savedByAwait snapshot)

/-!
An immediately invoked async function pauses before reading `live`.
The caller changes the binding, then either finishes or exits abruptly.
The two writes leave the same handler addresses in the same queue.
-/

private inductive Reader where
  | single
  | second
  | rejected

private def callAsync (body : List Stmt) : Stmt :=
  .expr (.call (.func (.mk (.fixed "") .asyncFn false [] body)) [])

private def program (reader : Reader) (flag : Bool) (last : Stmt) :=
  let pause := Stmt.expr (.prim .awaitValue [.null])
  let log := Stmt.expr (.prim .log [.var "live"])
  let read := callAsync [pause, log]
  let other := callAsync [pause]
  let input := Expr.obj [.getter (.str "then") (.mk (.fixed "get then") .method false [] [.throw (.num 41)])]
  let recover := callAsync [.tryCatch (.expr (.prim .awaitValue [input])) none log]
  let calls := match reader with
    | .single => [read]
    | .second => [other, read]
    | .rejected => [other, recover]
  Program.single ([.decl .let_ "live" .undef] ++ calls ++
    [.expr (.assign (.var "live") (.bool flag)), last])

-- Statement zero declares the only top-level binding.
private def live : Addr := ⟨1, 0⟩

private def retained (reader : Reader) (s : State World.probe) : IO (PLift (Retained s (.cell live))) := do
  let (handler, rejected) ← match reader, s.jobs.toList with
    | .single, [.reaction .fulfill none (some (.obj handler)) .null] => pure (handler, false)
    | .second, [.reaction .fulfill none (some (.obj _)) .null,
        .reaction .fulfill none (some (.obj handler)) .null] => pure (handler, false)
    | .rejected, [.reaction .fulfill none (some (.obj _)) .null,
        .reaction .reject none (some (.obj handler)) (.num 41)] => pure (handler, true)
    | _, _ => throw (IO.userError "wrong queue order, reaction kind or argument")
  let some (.awaitContinuation _ _ flag) := (s.objAt handler).bind Obj.code
    | throw (IO.userError "missing saved handler")
  unless flag == rejected do throw (IO.userError "wrong resumption control")
  -- Removing only the reader leaves its handler in the heap. The remaining
  -- jobs (if any) must not supply evidence for this binding.
  if savedByAwait { s with jobs := s.jobs.pop } (.cell live) then
    throw (IO.userError "unrelated work kept the reader's direct capture")
  if captured : savedByAwait s (.cell live) then return ⟨.ofSaved captured⟩
  throw (IO.userError "the paused frames lost the live binding")

private structure Witness (p : Program) (exit : Exit) (flag : Bool) where
  state : State World.probe
  value : Val
  seen : Reaches World.probe [] p exit (snapshot state value)
  kept : Retained state (.cell live)
  written : state.cellAt live = some ⟨some (.bool flag), true⟩

private def observe (reader : Reader) (flag : Bool) (last : Stmt) (exit : Exit) :
    IO (Witness (program reader flag last) exit flag) := do
  let p := program reader flag last
  let pack (s : State World.probe) (v : Val) (seen : Reaches World.probe [] p exit (snapshot s v)) :
      IO (Witness p exit flag) := do
    let ⟨kept⟩ ← retained reader s
    unless s.out.isEmpty && s.world.handed.isEmpty do
      throw (IO.userError "unexpected synchronous effects")
    if written : s.cellAt live = some ⟨some (.bool flag), true⟩ then
      return ⟨s, v, seen, kept, written⟩
    throw (IO.userError "unexpected value of the captured binding")
  match expected : exit, last, hit : Machine.runProgram World.probe [] 128 p with
  | .user .null, .throw .null, .throw .null s =>
    pack s .null ⟨_, ⟨128, hit, by simp⟩, expected, rfl⟩
  | .stop, .expr (.var _), .throw (.error .reference msg) s =>
    pack s (.error .reference msg) ⟨_, ⟨128, hit, by simp⟩, expected, rfl⟩
  | .stop, .expr (.prim (.unresolvedImport ..) _), .unknown (.model _) s =>
    pack s .undef ⟨_, ⟨128, hit, by simp⟩, expected, rfl⟩
  | _, _, _ => throw (IO.userError "expected an abrupt exit with a queued reaction")

private def distinguish (reader : Reader) (last : Stmt) (exit : Exit) :
    IO (PLift (¬ SameExit (fun _ => True) (program reader false last) (program reader true last) exit)) := do
  let left ← observe reader false last exit
  let right ← observe reader true last exit
  unless left.state.jobs == right.state.jobs do
    throw (IO.userError "the FIFO alone distinguishes these programs")
  return ⟨by
    intro same
    have preserved := (same.retained_cell trivial left.seen right.seen left.kept left.written).2
    rw [right.written] at preserved
    contradiction⟩

public def main : IO Unit := do
  for reader in [Reader.single, .second, .rejected] do
    let user := Stmt.throw .null
    let ⟨different⟩ ← distinguish reader user (.user .null)
    have _ : ¬ Equivalent .endings (fun _ => True) (program reader false user) (program reader true user) :=
      fun h => different (h.2 .null)
    for last in [Stmt.expr (.var "missing"), .expr (.prim (.unresolvedImport none "missing") [])] do
      let ⟨different⟩ ← distinguish reader last .stop
      have _ : ¬ Equivalent .upToStop (fun _ => True) (program reader false last) (program reader true last) :=
        fun h => different (h.2 .stop)
      pure ()
    for flag in [false, true] do
      let p := program reader flag (.expr .undef)
      let .ok () final := Machine.runProgram World.probe [] 128 p
        | throw (IO.userError "failed to drain the queued reactions")
      unless final.jobs.isEmpty && final.out == #[toString flag] do
        throw (IO.userError "the resumed function did not log the later write")
