module

public import Operations.GraphReadbackDelivery
public import Operations.GraphReadbackJobPrefix
import EsmSplit.CoreJS.Frame

@[expose] public section

namespace EsmSplit.Approaches.Operations.DeliveryCompletion

open CoreJS

variable {w : World}

structure Observation where
  named : Addr
  promise : Addr
  listener : PromiseReaction
  cap : PromiseCapability

/-- The ticket is checked against the live pending registration, including
the two resolving functions. The delivery address alone is insufficient. -/
def allocated (valid : State w → Addr → PromiseCapability → Bool) (parent : Addr)
    (o : Observation) (s : State w) : Bool :=
  (s.cellAt o.named).bind Binding.value == some (.obj o.promise) &&
  (s.objAt parent).bind Obj.promise == some (.pending [o.listener]) &&
  o.listener.capability == some o.cap && o.cap.promise == .obj o.promise &&
  (s.objAt o.promise).bind Obj.promise == some (.pending []) && valid s o.promise o.cap

def Observation.job (o : Observation) : Except Val Val → Job
  | .ok v => o.listener.job .fulfill v
  | .error reason => o.listener.job .reject reason

def requireState (test : State w → Bool) (msg : String) : M w Unit := fun s =>
  if test s then .ok () s else .unknown (.model msg) s

theorem requireState_ok {test : State w → Bool} {msg : String} {before after : State w}
    (ok : requireState test msg before = .ok () after) : test before = true ∧ after = before := by
  unfold requireState at ok
  split at ok <;> simp_all

/-- Require a normal listener return. Inspect the production step's intermediate
state so a listener that settled its promise ahead of the resolver cannot pass. -/
def finish (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (capture : State w → Addr → Bool) (o : Observation) (completion : Except Val Val)
    (progress : Addr) : M w (Val × Val) := do
  requireState (fun s => s.jobs[0]? == some (o.job completion)) "unexpected delivery head"
  let kind := match completion with | .ok _ => ReactionType.fulfill | .error _ => .reject
  let (promise, cap, handler, arg) ← checkReactionHead kind valid capture
  requireState (fun _ => promise == o.promise && cap == o.cap) "different delivery capability"
  let job := Job.reaction kind (some cap) (some (.obj handler)) arg
  let (outcome, mid) ← observeReaction fuel job "unsupported delivery resolver result"
  let .ok value := outcome | unknown "expected a normal delivery return"
  requireState (fun _ => (mid.objAt promise).bind Obj.promise == some (.pending []) &&
    valid mid promise cap) "delivery already resolved or wrong resolver"
  requireState (fun s => (s.objAt promise).bind Obj.promise == some (.fulfilled value) &&
    (s.cellAt o.named).bind Binding.value == some (.obj promise)) "wrong delivery settlement or identity"
  let live ← readCell progress
  pure (value, live)

def Finished (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (capture : State w → Addr → Bool) (o : Observation) (completion : Except Val Val)
    (progress : Addr) (before final : State w) (value live : Val) : Prop :=
  before.jobs[0]? = some (o.job completion) ∧
  (∃ handler arg later mid,
    Machine.stepExpectedJob fuel (o.job completion) before = .ok ⟨.ok value, mid, some .undef⟩ final ∧
    checkReactionHead (match completion with | .ok _ => .fulfill | .error _ => .reject)
      valid capture before = .ok (o.promise, o.cap, handler, arg) before ∧
    before.jobs.toList = o.job completion :: later ∧
    Machine.call fuel (.obj handler) .undef [arg] { before with jobs := later.toArray } = .ok value mid ∧
    (mid.objAt o.promise).bind Obj.promise = some (.pending []) ∧
    valid mid o.promise o.cap = true ∧
    Machine.call fuel o.cap.resolve .undef [value] mid = .ok .undef final) ∧
  (final.objAt o.promise).bind Obj.promise = some (.fulfilled value) ∧
  (final.cellAt o.named).bind Binding.value = some (.obj o.promise) ∧
  readCell progress final = .ok live final

private theorem read_same {cell : Addr} {before after : State w} {v : Val}
    (h : readCell cell before = .ok v after) : after = before := by
  cases hb : before.cellAt cell with
  | none => simp [readCell, M.bind_apply, getState, hb, throwErr, throwVal] at h
  | some b =>
    obtain ⟨value, mutableFlag⟩ := b
    cases value <;> simp [readCell, M.bind_apply, getState, hb, pure, throwErr, throwVal] at h
    exact h.2.symm

theorem finish_success {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
    {capture : State w → Addr → Bool} {o : Observation} {completion : Except Val Val}
    {progress : Addr} {before final : State w} {value live : Val}
    (ok : finish fuel valid capture o completion progress before = .ok (value, live) final) :
    Finished fuel valid capture o completion progress before final value live := by
  unfold finish at ok
  obtain ⟨_, _, checked, h0⟩ := bind_ok ok
  obtain ⟨head, rfl⟩ := requireState_ok checked
  obtain ⟨⟨promise, cap, handler, arg⟩, ready, taken, h1⟩ := bind_ok h0
  obtain rfl := checkReactionHead_same taken
  obtain ⟨_, _, checked, h2⟩ := bind_ok h1
  obtain ⟨same, rfl⟩ := requireState_ok checked
  simp only [Bool.and_eq_true, beq_iff_eq] at same
  obtain ⟨rfl, rfl⟩ := same
  obtain ⟨⟨outcome, mid⟩, reached, ran, h3⟩ := bind_ok h2
  cases outcome with
  | error => cases h3
  | ok v =>
    obtain ⟨later, fifo, called, resolved⟩ := observeReaction_calls ran
    obtain ⟨_, _, checked, h4⟩ := bind_ok h3
    obtain ⟨pending, rfl⟩ := requireState_ok checked
    obtain ⟨_, _, checked, h5⟩ := bind_ok h4
    obtain ⟨settled, rfl⟩ := requireState_ok checked
    obtain ⟨v', stop, read, done⟩ := bind_ok h5
    obtain rfl := read_same read
    simp only [Bool.and_eq_true, beq_iff_eq] at pending settled head
    simp [pure] at done
    obtain ⟨⟨rfl, rfl⟩, rfl⟩ := done
    have sameHead := head
    rw [← Array.getElem?_toList, fifo, List.getElem?_cons_zero] at sameHead
    rw [Option.some.inj sameHead] at fifo
    exact ⟨head, ⟨handler, arg, later, mid, ReactionTrace.observe_checked head ran,
        taken, fifo, called, pending.1, pending.2, resolved⟩,
      settled.1, settled.2, read⟩

structure Result (w : World) where
  trace : RetainedDelivery.Trace w
  value : Val
  live : Val

def complete (fuel : Nat) (valid : State w → Addr → PromiseCapability → Bool)
    (bound : State w → BoundFunctions.State) (target : RetainedDelivery.Target) (waiting : Job)
    (capture : State w → Addr → Bool) (jobs : List Job) (o : Observation) : M w (Result w) := do
  requireState (allocated valid target.promise o) "different delivery registration"
  let t ← RetainedDelivery.trace fuel valid bound target waiting capture jobs
  let (value, live) ← finish fuel valid capture o t.completion target.progress
  pure ⟨t, value, live⟩

/-- A finite prefix ends at the named delivery, not at a queue checkpoint.
The waiting handler's completion selects the final job. The checked prefix
can resume the production drain with any remaining budget. -/
theorem complete_success {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
    {bound : State w → BoundFunctions.State} {target : RetainedDelivery.Target} {waiting : Job}
    {capture : State w → Addr → Bool} {jobs : List Job} {o : Observation}
    {before final : State w} {r : Result w}
    (ok : complete fuel valid bound target waiting capture jobs o before = .ok r final) :
    Machine.runJobPrefix fuel (waiting :: (jobs ++ [o.job r.trace.completion])) before = .ok () final ∧
    allocated valid target.promise o before = true ∧
    ∃ last,
      RetainedDelivery.step fuel valid bound target waiting before =
        .ok (r.trace.completion, r.trace.returned) r.trace.settled ∧
      ReactionTrace.steps fuel valid capture jobs r.trace.settled = .ok r.trace.later last ∧
      Finished fuel valid capture o r.trace.completion target.progress last final r.value r.live := by
  unfold complete at ok
  obtain ⟨_, _, checked, h8⟩ := bind_ok ok
  obtain ⟨observed, rfl⟩ := requireState_ok checked
  obtain ⟨t, last, traced, h9⟩ := bind_ok h8
  obtain ⟨⟨value, live⟩, stop, finished, done⟩ := bind_ok h9
  simp [pure] at done
  obtain ⟨rfl, rfl⟩ := done
  obtain ⟨head, kept, stepped, later⟩ := RetainedDelivery.trace_success traced
  have done := finish_success finished
  refine ⟨?_, observed, last, stepped, later, done⟩
  have first := RetainedDelivery.step_checked head kept stepped
  obtain ⟨_, _, _, _, lastStep, _⟩ := done.2.1
  simp only [Machine.runJobPrefix, first, Res.bindM]
  rw [Machine.runJobPrefix_append, ReactionTrace.steps_prefix later]
  change Machine.runJobPrefix fuel [o.job t.completion] last = _
  simp only [Machine.runJobPrefix, lastStep, Res.bindM, pure]

/-- Start at the state actually produced by the installed first reaction.
A stopped prefix is never used as the seed for the remaining jobs. -/
def resume (next : M w (Result w)) : Res w (ThenRejection.Observation × State w) → Res w (Result w) :=
  fun prior => prior.bindM fun _ => next

theorem staged_eq {source installed : Program} {actual : Except String Program}
    {templates : List LinkedInput.TemplateSite} {display : Display} {fuel : Nat}
    {module : String} {final : State w} (valid : State w → Addr → PromiseCapability → Bool)
    (cells : ThenRejection.Cells) (sourceRun : beforeJobs w display fuel source = .ok () final)
    (installation : reinstall actual templates = .ok installed)
    (readback : StartupTraceReadback installed display fuel module "progress"
      cells.progress final (.ok ()) (readCell cells.progress final))
    (next : M w (Result w)) :
    (resume next <$> ThenRejection.staged w valid cells display fuel actual templates) =
      .ok (resume next (ThenRejection.run w valid cells display fuel source)) := by
  rw [ThenRejection.staged_eq valid cells sourceRun installation readback]
  rfl

/-- Invert success on the decoded and installed run itself. In particular
neither a stopped first reaction nor a shorter FIFO prefix can supply the
state from which the resolver and final public read are witnessed. -/
theorem staged_success {actual : Except String Program} {templates : List LinkedInput.TemplateSite}
    {display : Display} {fuel : Nat} {valid : State w → Addr → PromiseCapability → Bool}
    {cells : ThenRejection.Cells} {bound : State w → BoundFunctions.State}
    {target : RetainedDelivery.Target} {waiting : Job} {capture : State w → Addr → Bool}
    {jobs : List Job} {o : Observation} {final : State w} {r : Result w}
    (ok : (resume (complete fuel valid bound target waiting capture jobs o) <$>
        ThenRejection.staged w valid cells display fuel actual templates) = .ok (.ok r final)) :
    ∃ first before last,
      ThenRejection.staged w valid cells display fuel actual templates = .ok (.ok first before) ∧
      Machine.runJobPrefix fuel (waiting :: (jobs ++ [o.job r.trace.completion])) before = .ok () final ∧
      allocated valid target.promise o before = true ∧
      RetainedDelivery.step fuel valid bound target waiting before =
        .ok (r.trace.completion, r.trace.returned) r.trace.settled ∧
      ReactionTrace.steps fuel valid capture jobs r.trace.settled = .ok r.trace.later last ∧
      Finished fuel valid capture o r.trace.completion target.progress last final r.value r.live := by
  cases prior : ThenRejection.staged w valid cells display fuel actual templates with
  | error => rw [prior] at ok; cases ok
  | ok result =>
    rw [prior] at ok
    have finished := Except.ok.inj ok
    unfold resume at finished
    obtain ⟨first, before, rfl, ran⟩ := Res.bindM_ok finished
    obtain ⟨prefixRun, registered, last, stepped, later, done⟩ := complete_success ran
    exact ⟨first, before, last, rfl, prefixRun, registered, stepped, later, done⟩

end EsmSplit.Approaches.Operations.DeliveryCompletion

end
