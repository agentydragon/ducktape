module

public import EsmSplit.CoreJS.MachineJob
public import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
public import Operations.GraphReadbackTrace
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

/-- The accepted then callback must still be the handler captured by the
traced job, and its `progress` binding must still point at the public cell. -/
def validThenHandler (expectedHandler progressCell : Addr)
    (state : State w) (handler : Addr) : Bool :=
  handler == expectedHandler &&
    match (state.objAt handler).bind Obj.code with
    | some (.closure _ captured _) => captured.vars.lookup "progress" == some progressCell
    | _ => false

/-- Validate the actual head before removing it. Both normal and abrupt
handler completions use the same capability and closure checks. -/
def inspectReactionHead {w : World} (expected : ReactionType)
    (validCapabilityFor : State w → Addr → PromiseCapability → Bool)
    (validHandlerFor : State w → Addr → Bool) (before : State w) :
    Except String (Addr × PromiseCapability × Addr × Val) := do
  let .reaction kind (some capability) (some (.obj handler)) argument :: _ :=
      before.jobs.toList
    | throw "the FIFO head is not an ordinary then reaction"
  unless kind == expected do throw "unexpected reaction type at the FIFO head"
  let .obj promise := capability.promise
    | throw "the then reaction capability does not contain a modeled Promise"
  let some promiseObject := before.objAt promise | throw "model: no object at the address"
  if promiseObject.proxy.isSome then throw "unsupported Proxy internal method"
  let some (.pending _) := promiseObject.promise
    | throw "the then reaction capability Promise is not pending"
  unless validCapabilityFor before promise capability do
    throw "the then reaction capability has malformed resolving functions"
  unless validHandlerFor before handler do
    throw "the then reaction handler does not retain the traced public-cell capture"

  pure (promise, capability, handler, argument)

def checkReactionHead {w : World} (kind : ReactionType)
    (valid : State w → Addr → PromiseCapability → Bool) (capture : State w → Addr → Bool) :
    M w (Addr × PromiseCapability × Addr × Val) := fun before =>
  match inspectReactionHead kind valid capture before with
  | .error msg => .unknown (.model msg) before
  | .ok record => .ok record before

abbrev checkThenHead {w : World} := @checkReactionHead w .fulfill

/-- Preflight cannot dequeue or change the state passed to the machine. -/
theorem checkReactionHead_same {w : World} {kind : ReactionType}
    {valid : State w → Addr → PromiseCapability → Bool} {capture : State w → Addr → Bool}
    {s t : State w} {record} (ok : checkReactionHead kind valid capture s = .ok record t) :
    t = s := by
  unfold checkReactionHead at ok
  split at ok <;> cases ok
  rfl

/-- Record both queue boundaries from one production step. Unlike the optional
checker we propagate the exact stop, including the queue after a blocked call. -/
def observeReaction {w : World} (fuel : Nat) (expected : Job) (unsupported : String) :
    M w (Except Val Val × State w) := fun s =>
  match Machine.stepJob fuel s with
  | .ok none t => .unknown (.model "missing reaction") t
  | .ok (some (job, r)) t =>
    if job = expected ∧ s.jobs.toList.tail <+: r.returned.jobs.toList ∧
        r.returned.jobs.toList <+: t.jobs.toList then
      if r.resolverResult = some .undef then .ok (r.completion, r.returned) t
      else .unknown (.model unsupported) t
    else .unknown (.model "unexpected reaction or reordered queue") t
  | .throw v t => .throw v t
  | .unknown why t => .unknown why t
  | .fuel => .fuel
  | .violated p => .violated p

theorem observeReaction_success {w : World} {fuel : Nat} {job : Job} {msg : String}
    {s mid t : State w} {completion : Except Val Val}
    (ok : observeReaction fuel job msg s = .ok (completion, mid) t) :
    ∃ checked : Machine.CheckedJob fuel s job,
      checked.result = ⟨completion, mid, some .undef⟩ ∧ checked.after = t := by
  unfold observeReaction at ok
  split at ok <;> try contradiction
  rename_i actual r after ran
  split at ok <;> try contradiction
  rename_i matched
  split at ok <;> try contradiction
  rename_i answer
  obtain ⟨rfl, queues⟩ := matched
  cases ok
  exact ⟨⟨r, t, ran, queues.1, queues.2⟩, by cases r; simp_all, rfl⟩

/-- The machine ran the recorded handler on the old tail and settled that
same capability from the actual handler state. -/
theorem observeReaction_calls {w : World} {fuel : Nat} {kind : ReactionType}
    {cap : PromiseCapability} {handler : Addr} {arg : Val} {msg : String}
    {s mid t : State w} {completion : Except Val Val}
    (ok : observeReaction fuel (.reaction kind (some cap) (some (.obj handler)) arg) msg s =
      .ok (completion, mid) t) :
    ∃ later, s.jobs.toList = .reaction kind (some cap) (some (.obj handler)) arg :: later ∧
      match completion with
      | .ok v =>
        Machine.call true fuel (.obj handler) .undef [arg] { s with jobs := later.toArray } = .ok v mid ∧
        Machine.call true fuel cap.resolve .undef [v] mid = .ok .undef t
      | .error e =>
        Machine.call true fuel (.obj handler) .undef [arg] { s with jobs := later.toArray } = .throw e mid ∧
        Machine.call true fuel cap.reject .undef [e] mid = .ok .undef t := by
  obtain ⟨checked, result, rfl⟩ := observeReaction_success ok
  have ran := checked.ran
  rw [result] at ran
  obtain ⟨later, answer, fifo, same, calls⟩ := Machine.stepJob_calls ran
  cases same
  cases completion <;> exact ⟨later, fifo, calls⟩

/-- Run only one ordinary fulfilled `.then` job whose handler returns
`undefined`. The queue head is removed before the handler runs, and the
capability's own resolving functions must settle its pending intrinsic
promise to that exact primitive. The stored handler must retain the expected
public-cell capture. Other heads, malformed records, abrupt handler outcomes,
and results needing Promise resolution stop without success. This is a local
step, not a host checkpoint or queue-draining claim. -/
def runThenFulfillmentHead {w : World} (fuel : Nat)
    (validCapabilityFor : State w → Addr → PromiseCapability → Bool)
    (validHandlerFor : State w → Addr → Bool) : M w (Addr × Val) := do
  let (promise, capability, handler, argument) ← checkThenHead validCapabilityFor validHandlerFor
  let job := Job.reaction .fulfill (some capability) (some (.obj handler)) argument
  let (completion, _) ← observeReaction fuel job
    "the then capability resolve function returned an unsupported result"
  let .ok result := completion | unknown "expected a normal then handler return"
  let .undef := result
    | unknown "the then handler result is not the supported undefined primitive"
  let settled ← getNonProxyObj promise
  unless settled.promise == some (.fulfilled .undef) do
    unknown "the then capability did not fulfill its own Promise with undefined"
  pure (promise, result)

/-- Run the checked machine to the pre-drain checkpoint and then the one supported FIFO head.
Startup failures retain their original result; only a normal completed startup
reaches the bounded job step. -/
def runCheckedStartupThenHead (w : World)
    (validCapabilityFor : State w → Addr → PromiseCapability → Bool)
    (validHandlerFor : State w → Addr → Bool)
    (display : Display) (fuel : Nat) (program : Program) : Res w (Addr × Val) :=
  match beforeJobs w display fuel program with
  | .ok () state => runThenFulfillmentHead fuel validCapabilityFor validHandlerFor state
  | .throw value state => .throw value state
  | .unknown why state => .unknown why state
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- Decode the staged program's template installation at runtime before
running its startup and one bounded FIFO head. An installation error remains
`none`; the caller may only treat success as a modeled run. -/
def runDecodedStartupThenHead (w : World)
    (validCapabilityFor : State w → Addr → PromiseCapability → Bool)
    (validHandlerFor : State w → Addr → Bool)
    (display : Display) (fuel : Nat) {actual : Except String Program}
    (templates : List LinkedInput.TemplateSite) : Option (Res w (Addr × Val)) :=
  match actual >>= (LinkedInput.installTemplates · templates) with
  | .error _ => none
  | .ok installed => some (runCheckedStartupThenHead w validCapabilityFor validHandlerFor display fuel installed)

/-- The source trace and the staged installed trace end in the same concrete
state. Stepping the actual staged installation therefore gives the same
result and post-state as stepping that traced state directly. -/
theorem runDecodedStartupThenHead_eq_of_traceReadback
    {w : World} {source installed : Program} {actual : Except String Program}
    {templates : List LinkedInput.TemplateSite} {display : Display} {fuel : Nat}
    {module : String} {cell : Addr} {final : State w}
    (validCapabilityFor : State w → Addr → PromiseCapability → Bool)
    (validHandlerFor : State w → Addr → Bool)
    (sourceRun : beforeJobs w display fuel source = .ok () final)
    (installation : (actual >>= (LinkedInput.installTemplates · templates)) = .ok installed)
    (progressReadback : StartupTraceReadback installed display fuel module "progress"
      cell final (.ok ()) (readCell cell final)) :
    some (runCheckedStartupThenHead w validCapabilityFor validHandlerFor display fuel source) =
      runDecodedStartupThenHead (actual := actual) w validCapabilityFor validHandlerFor display fuel templates := by
  unfold runDecodedStartupThenHead
  rw [installation]
  obtain ⟨target, cells, resolved, member, trace, installedRun, read⟩ := progressReadback
  simp [runCheckedStartupThenHead, sourceRun, installedRun]

/-- An exact completed startup match gives both programs the same full state,
including their queued jobs. Applying the same bounded head step therefore
produces the same result and post-state. -/
theorem runCheckedStartupThenHead_eq_of_match {w : World} {before after : Program} {display : Display}
    {fuel : Nat} {final : State w}
    (validCapabilityFor : State w → Addr → PromiseCapability → Bool)
    (validHandlerFor : State w → Addr → Bool)
    (matched : beforeJobs w display fuel before = .ok () final ∧
      beforeJobs w display fuel after = .ok () final) :
    runCheckedStartupThenHead w validCapabilityFor validHandlerFor display fuel before =
      runCheckedStartupThenHead w validCapabilityFor validHandlerFor display fuel after := by
  unfold runCheckedStartupThenHead
  rw [matched.1, matched.2]

end EsmSplit.Approaches.Operations

end
