module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
public import Operations.UnitTrace

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS

/-- The ECMAScript startup world records the two resolving functions against
the promise in each `PromiseCapability`. Require that exact pair before
stepping a queued job. -/
def validCapability (handed : Array Addr)
    (resolvers : List (String × (WVal × Bool))) (promise : Addr)
    (capability : PromiseCapability) : Bool :=
  match capability.resolve, capability.reject with
  | .host resolve, .host reject =>
    match handed.toList.findIdx? (· == promise) with
    | none => false
    | some handle =>
      let resolvesPromise := match resolvers.lookup resolve with
        | some (.handle target, false) => target == handle
        | _ => false
      let rejectsPromise := match resolvers.lookup reject with
        | some (.handle target, true) => target == handle
        | _ => false
      resolve != reject && resolvesPromise && rejectsPromise
  | _, _ => false

/-- Run only one ordinary fulfilled `.then` job whose handler returns
`undefined`. The queue head is removed before the handler runs, and the
capability's own resolving functions must settle its pending intrinsic
promise to that exact primitive. Other heads, malformed records, abrupt
handler outcomes, and results needing Promise resolution stop without success.
This is a local step, not a host checkpoint or queue-draining claim. -/
def runThenFulfillmentHead {w : World} (fuel : Nat)
    (validCapabilityFor : State w → Addr → PromiseCapability → Bool) :
    M w (Addr × Val) := do
  let before ← getState
  let .reaction .fulfill (some capability) (some (.obj handler)) argument :: later :=
      before.jobs.toList
    | unknown "the FIFO head is not a supported fulfilled then reaction"
  let .obj promise := capability.promise
    | unknown "the then reaction capability does not contain a modeled Promise"
  let promiseObject ← getNonProxyObj promise
  let some (.pending _) := promiseObject.promise
    | unknown "the then reaction capability Promise is not pending"
  unless validCapabilityFor before promise capability do
    unknown "the then reaction capability has malformed resolving functions"

  modifyState fun state => { state with jobs := later.toArray }
  let result ← callFn fuel (.obj handler) .undef [argument]
  let .undef := result
    | unknown "the then handler result is not the supported undefined primitive"
  let resolved ← callFn fuel capability.resolve .undef [result]
  unless resolved == .undef do
    unknown "the then capability resolve function returned an unsupported result"
  let settled ← getNonProxyObj promise
  unless settled.promise == some (.fulfilled .undef) do
    unknown "the then capability did not fulfill its own Promise with undefined"
  pure (promise, result)

/-- Run the checked synchronous startup and then the one supported FIFO head.
Startup failures retain their original result; only a normal completed startup
reaches the bounded job step. -/
def runCheckedStartupThenHead (w : World)
    (validCapabilityFor : State w → Addr → PromiseCapability → Bool)
    (display : Display) (fuel : Nat) (program : Program) : Res w (Addr × Val) :=
  match runProgram w display fuel program with
  | .ok () state => runThenFulfillmentHead fuel validCapabilityFor state
  | .throw value state => .throw value state
  | .unknown why state => .unknown why state
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- An exact completed startup match gives both programs the same full state,
including their queued jobs. Applying the same bounded head step therefore
produces the same result and post-state. -/
theorem runCheckedStartupThenHead_eq_of_match {w : World} {before after : Program} {display : Display}
    {fuel : Nat} {final : State w}
    (validCapabilityFor : State w → Addr → PromiseCapability → Bool)
    (matched : EsmSplit.Approaches.Operations.StartupMatch before after w display fuel final) :
    runCheckedStartupThenHead w validCapabilityFor display fuel before =
      runCheckedStartupThenHead w validCapabilityFor display fuel after := by
  unfold runCheckedStartupThenHead
  rw [matched.source, matched.candidate]

end EsmSplit.Approaches.Operations

end
