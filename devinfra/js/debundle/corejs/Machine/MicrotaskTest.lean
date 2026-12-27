module

import CoreJS.Machine.Basic
import CoreJS.Runtime.Web.Startup

public section

open CoreJS CoreJS.Machine

private abbrev window := Startup.world {}

private def closure (env : Env) (body : List Stmt) : M window Val := do
  let .val handler ← Machine.run 256 (.expr env (.func (.mk (.fixed "") .normal false [] body)), [])
    | unknown "expected a function"
  pure handler

/-- The first callback queues the same closure twice before throwing.
A reaction already waiting must settle its promise before either copy runs. -/
private def prepare : M window (Val × Val × Addr) := do
  let invoke := Machine.call 256
  let queue := Val.host (.embedder WebName.queueMicrotask)
  let nested ← closure { vars := [], this := .undef } [.throw (.num 8)]
  let enqueue ← newCell ⟨some queue, false⟩
  let captured ← newCell ⟨some nested, false⟩
  let env : Env := { vars := [("enqueue", enqueue), ("nested", captured)], this := .undef }
  let add := Stmt.expr (.call (.var "enqueue") [.var "nested"])
  let first ← closure env [add, add, .throw (.num 7)]
  let .undef ← invoke queue (.host (.embedder "window")) [first] | unknown "wrong queueMicrotask result"
  let source ← invoke (.host Promise.resolve) (.host Promise.identity) [.num 5]
  let .obj derived ← invoke (.host Promise.prototypeThen) source [] | unknown "missing derived promise"
  pure (first, nested, derived)

def main : IO Unit := do
  let .ok (first, nested, derived) before := prepare (initialState window 1 [])
    | throw (IO.userError "could not schedule Window jobs")
  let [.microtask callback, reaction] := before.jobs.toList | throw (IO.userError "wrong initial queue")
  unless callback == first do throw (IO.userError "lost the callback handle")
  let .fuel := stepJob 0 before | throw (IO.userError "fuel exhaustion became a callback exception")
  let .ok (some (_, result)) after := stepJob 256 before | throw (IO.userError "callback aborted dispatch")
  let .error (.num 7) := result.completion | throw (IO.userError "wrong exception")
  unless result.resolverResult.isNone && after.microtaskErrors == #[.num 7] &&
      after.jobs.toList == [reaction, .microtask nested, .microtask nested] do
    throw (IO.userError "lost the waiting reaction or a nested callback")
  let .fuel := drainJobs 256 3 before | throw (IO.userError "ignored a pending callback at exhaustion")
  for budget in [4, 5] do
    let .unknown (.model "uncaught exception in queueMicrotask callback") done := drainJobs 256 budget before
      | throw (IO.userError "certified a checkpoint with uncaught exceptions")
    unless done.jobs.isEmpty && done.microtaskErrors == #[.num 7, .num 8, .num 8] &&
        (done.objAt derived).bind Obj.promise == some (.fulfilled (.num 5)) do
      throw (IO.userError "an exception prevented later work")

end
