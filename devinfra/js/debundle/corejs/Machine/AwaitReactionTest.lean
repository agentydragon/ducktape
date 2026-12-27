module

import CoreJS.Machine.AwaitReaction

public section

open CoreJS CoreJS.AwaitReaction

private abbrev Store := State World.probe

private structure Paused where
  outer : Addr
  input : Addr
  seen : Addr
  state : Store

/-- The input's then getter records the live binding and throws 41.
Calling the function and changing the binding are synchronous. No job
has run when the caller gets its promise back. -/
private def prepare (body : List Stmt) : M World.probe Paused := do
  let live ← newCell ⟨some (.num 2), true⟩
  let seen ← newCell ⟨some .undef, true⟩
  let env : Env := { vars := [("live", live), ("seen", seen)], this := .undef }
  let getter := Func.mk (.fixed "get then") .method false []
    [.expr (.assign (.var "seen") (.var "live")), .throw (.num 41)]
  let g ← alloc { proto := some functionProto, props := [], code := some (.closure getter env []) }
  let input ← alloc { proto := none, props := [("then", .accessor (.obj g) .undef true true)] }
  let cell ← newCell ⟨some (.obj input), false⟩
  let closed := { env with vars := ("input", cell) :: env.vars }
  let .val f ← Machine.run 128 (.expr closed (.func (.mk (.fixed "") .asyncArrow false [] body)), [])
    | unknown "missing async function"
  let .obj outer ← Machine.call 128 f .undef [] | unknown "missing outer promise"
  setCell live (.num 9)
  return ⟨outer, input, seen, ← getState⟩

private def start (body : List Stmt) (kind : ReactionType) (argument observed : Val) : IO Paused := do
  let .ok p _ := prepare body { initialState World.probe 1 [] with region := 1 }
    | throw (IO.userError "async call failed before suspension")
  let [.reaction actual none (some (.obj handler)) value] := p.state.jobs.toList
    | throw (IO.userError "expected one await reaction")
  unless actual == kind && value == argument && (p.state.cellAt p.seen).bind Binding.value == some observed &&
      (p.state.objAt p.outer).bind Obj.promise == some (.pending []) do
    throw (IO.userError "wrong argument, getter timing or outer promise at suspension")
  -- Changing only the job's kind cannot change the saved handler code.
  let wrong := if kind == .reject then ReactionType.fulfill else .reject
  let swapped := Job.reaction wrong none (some (.obj handler)) value
  if (resume 128 { p.state with jobs := JobQueue.empty.enqueueAll [swapped] }).isSome then
    throw (IO.userError "resumed a mismatched handler")
  let some (_, .fuel) := resume 0 p.state | throw (IO.userError "zero fuel finished the body")
  let .fuel := Machine.stepJob 1 p.state | throw (IO.userError "dispatch supplied extra body fuel")
  return p

private def checkStep (p : Paused) (expected : PromiseSlot) (seen : Val) : IO Store := do
  let .ok (some (job, result)) t := Machine.stepJob 129 p.state
    | throw (IO.userError "the continuation did not run")
  let .ok (.obj answer) := result.completion | throw (IO.userError "handler failed to return a promise")
  unless p.state.jobs.toList.head? == some job && answer == p.outer && result.resolverResult.isNone &&
      (t.objAt p.outer).bind Obj.promise == some expected && (t.cellAt p.seen).bind Binding.value == some seen do
    throw (IO.userError "wrong reaction, handler report, getter effect or promise slot")
  return t

private def awaitInput : Expr := .prim .awaitValue [.var "input"]

private def recover (e : Expr) : Stmt :=
  .tryCatch (.block [.ret awaitInput]) (some "reason") (.block [.ret e])

private def tick : Stmt := .expr (.prim .awaitValue [.num 0])

def main : IO Unit := do
  -- A throwing then getter rejects the await wrapper immediately. Its
  -- caller still holds a pending promise until the queued rejection runs.
  let p ← start [.ret awaitInput] .reject (.num 41) (.num 2)
  match body : resume 128 p.state with
  | some (promise, .throw reason returned) =>
    unless promise == p.outer && reason == .num 41 && returned.jobs.isEmpty &&
        (returned.objAt promise).bind Obj.promise == some (.pending []) do
      throw (IO.userError "the raw throw settled the outer promise")
    match ran : Machine.stepJob 129 p.state with
    | .ok (some (_, _)) _ =>
      have _resolution := (stepJob_complete_iff body .threw).mp ran
      pure ()
    | _ => throw (IO.userError "the rejection escaped the reaction")
  | _ => throw (IO.userError "the saved frames lost the rejection")
  let _ ← checkStep p (.rejected (.num 41)) (.num 2)

  -- The same reason enters catch after the synchronous caller wrote 9.
  let caught ← start [recover (.binary .add (.var "reason") (.var "live"))] .reject (.num 41) (.num 2)
  let some (_, .ok (.flow (.ret (.num 50))) _) := resume 128 caught.state
    | throw (IO.userError "catch lost the reason or the intervening write")
  let _ ← checkStep caught (.fulfilled (.num 50)) (.num 2)

  -- Returning the object reads then at resolution. Throwing the same
  -- object preserves its identity without running that getter.
  let ret ← start [tick, .ret (.var "input")] .fulfill (.num 0) .undef
  let some (_, .ok (.flow (.ret (.obj raw))) beforeGet) := resume 128 ret.state
    | throw (IO.userError "missing raw object return")
  unless raw == ret.input && (beforeGet.cellAt ret.seen).bind Binding.value == some .undef do
    throw (IO.userError "read then before resolving the return")
  let _ ← checkStep ret (.rejected (.num 41)) (.num 9)
  let abrupt ← start [tick, .throw (.var "input")] .fulfill (.num 0) .undef
  let _ ← checkStep abrupt (.rejected (.obj abrupt.input)) .undef

  -- Awaiting again in catch queues a fulfillment behind the old tail.
  -- The first handler returns the still-pending outer promise.
  let twice ← start [recover (.prim .awaitValue [.var "reason"])] .reject (.num 41) (.num 2)
  let some (_, .ok (.paused (.num 41) _) _) := resume 128 twice.state
    | throw (IO.userError "catch did not suspend a second time")
  let [old] := twice.state.jobs.toList | throw (IO.userError "missing control job")
  let queued := { twice.state with jobs := twice.state.jobs.enqueue old }
  let mid ← checkStep { twice with state := queued } (.pending []) (.num 2)
  let [first, .reaction .fulfill none (some (.obj _)) (.num 41)] := mid.jobs.toList
    | throw (IO.userError "second await did not append its own reaction")
  unless first == old do throw (IO.userError "repeat suspension overtook the old tail")
  let next ← checkStep twice (.pending []) (.num 2)
  let final ← checkStep { twice with state := next } (.fulfilled (.num 41)) (.num 2)
  unless final.jobs.isEmpty do throw (IO.userError "the last resume left work behind")

end
