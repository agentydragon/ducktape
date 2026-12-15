module

import EsmSplit.CoreJS.JobPrefix
import EsmSplit.CoreJS.Runtime.Web.Startup

public section

open CoreJS CoreJS.Machine

private abbrev window := Startup.world {}

/-- Both closures capture the same binding. Resolving the thenable queues
its listener behind the already waiting Window callback. -/
private def prepare (flag : Bool) : M window Addr := do
  let cell ← newCell ⟨some (.bool flag), true⟩
  let env : Env := { vars := [("flag", cell)], this := .undef }
  let .val method ← Machine.run true 256
      (.expr env (.func (.mk (.fixed "") .normal false ["resolve", "reject"]
        [.expr (.call (.var "resolve") [.var "flag"])])), [])
    | unknown "expected a then method"
  let receiver ← alloc { proto := none, props := [("then", .data method true true true)] }
  let invoke := Machine.call true 256
  let source ← invoke (.host Promise.resolve) (.host Promise.identity) [.obj receiver]
  let .obj listener ← invoke (.host Promise.prototypeThen) source [] | unknown "missing derived promise"
  let .val callback ← Machine.run true 256
      (.expr env (.func (.mk (.fixed "") .normal false [] [.throw (.var "flag")])), [])
    | unknown "expected a callback"
  let _ ← invoke (.host WebName.queueMicrotask) .undef [callback]
  pure listener

private def check (flag : Bool) : IO (Array Job) := do
  let .ok listener before := prepare flag (initialState window 1 [])
    | throw (IO.userError "failed to prepare a thenable and callback")
  let [first, second] := before.jobs.toList | throw (IO.userError "wrong initial queue")
  let .resolveThenable .. := first | throw (IO.userError "expected a thenable job")
  let .microtask _ := second | throw (IO.userError "expected a callback")
  let .unknown _ rejected := runJobPrefix 256 [second, first] before
    | throw (IO.userError "accepted the wrong order")
  let .ok () mid := runJobPrefix 256 [first] before | throw (IO.userError "thenable step failed")
  let [waiting, added] := mid.jobs.toList | throw (IO.userError "missing nested reaction")
  unless waiting == second && rejected.jobs == mid.jobs do
    throw (IO.userError "expected head selected the job or nested work overtook the callback")
  let .fuel := drainJobs 256 2 before | throw (IO.userError "ignored pending nested reaction")
  let .ok () final := runJobPrefix 256 [first, second, added] before
    | throw (IO.userError "expected all three jobs")
  unless final.jobs.isEmpty && final.microtaskErrors == #[.bool flag] &&
      (final.objAt listener).bind Obj.promise == some (.fulfilled (.bool flag)) do
    throw (IO.userError "lost a captured value or stopped dispatch on callback error")
  let .unknown _ _ := drainJobs 256 3 before | throw (IO.userError "certified a callback error")
  pure before.jobs

def main : IO Unit := do
  let left ← check true
  let right ← check false
  unless left == right do throw (IO.userError "the two initial queues must be identical")

end
